# Spike P0 — Năng lực MediaMTX (đo thật)

**Ngày:** 2026-07-25 | **MediaMTX:** v1.19.3 | **Môi trường:** Docker Desktop 29.1.3, Windows 11
**Nguồn:** camera giả (ffmpeg `testsrc2` 1280x720@25, H264 Baseline, GOP 25) publish RTSP

Mọi kết luận dưới đây dựa trên curl output / log / ls thật. Không trích docs.

---

## Tóm tắt quyết định

| Câu | Kết quả | Ảnh hưởng |
|---|---|---|
| S1 playback `/list` + `/get` + seek | **CÓ** (Range: **KHÔNG**) | P4 **nhánh A** khả thi, nhưng player phải tự request lại |
| S2 tốc độ 2x/4x | **CHƯA ĐO** (cần browser) | Còn treo — xem "Chưa trả lời" |
| S3 hook segment-complete | **CÓ, nhưng image mặc định không chạy được** | Bắt buộc tag `-ffmpeg`; hook dùng `wget` |
| S4a auth hook forward query | **CÓ** — nhưng trường `token` **luôn rỗng** | Phải parse token từ `query`, KHÔNG đọc `token` |
| S4b auth hook trên `:9996` | **CÓ enforce** | **P4 nhánh A an toàn** — bác bỏ rủi ro kho recording lộ |
| S5 cơ chế reconnect | **ĐÃ ĐO** (chế độ pull): retry ~12–13s, phục hồi ~10s | P1 mở khoá. `sourceOnDemandCloseAfter` là sai |
| S6 PATCH runtime per-path | **CÓ** (HTTP 200, giá trị đổi thật) | P3 patch record config qua API được |
| S7 metrics FPS/bitrate | **KHÔNG CÓ FPS, KHÔNG CÓ BITRATE** | P7 phải tự tính/tự đo — xem chi tiết |

---

## S1 — Playback server `:9996`

```
GET /list?path=cam-test
[{"start":"2026-07-25T06:08:21.065266Z","duration":16,
  "url":"http://localhost:9996/get?duration=16&path=cam-test&start=..."}]

GET /get?path=cam-test&start=<rfc3339>&duration=10&format=mp4
HTTP 200  bytes=8357025  time=0.043s

Seek giữa segment (start +15s), duration=8
HTTP 200  bytes=6716554
```

**Range KHÔNG được hỗ trợ:**
```
GET /get?... với header  Range: bytes=0-1023
HTTP/1.1 200 OK
Accept-Ranges: none
```

### Hệ quả cho P4
- Seek phải làm bằng cách **gọi lại `/get` với `start` mới**, không dùng HTTP Range.
- Do đó **không dùng được `<video src="...">` trần**: trình duyệt cần Range để tua trong
  MP4 progressive. Player phải tự quản lý, đổi `src` theo mỗi lần seek.
- Plan đã dự phòng ("Seek = HTTP Range **hoặc** gọi lại `/get`") nên không phải sửa kiến trúc,
  nhưng phải bỏ nhánh Range khỏi mô tả và ghi rõ ràng buộc player.

---

## S3 — Hook segment-complete

**Image mặc định `bluenviron/mediamtx:latest` là scratch:**
```
$ docker run --rm --entrypoint sh bluenviron/mediamtx:latest -c "echo hi"
exec: "sh": executable file not found in $PATH
```

**Tag `-ffmpeg` là Alpine và có công cụ:**
```
sh:      OK
wget:    /usr/bin/wget
ffmpeg:  /usr/bin/ffmpeg
ffprobe: /usr/bin/ffprobe
curl:    MISSING
```

### Hệ quả
- **Bắt buộc dùng `bluenviron/mediamtx:1.19.3-ffmpeg`.** Với image mặc định,
  `runOnRecordSegmentComplete` không thể chạy bất kỳ lệnh nào — và ta sẽ kết luận nhầm là
  "MediaMTX không có hook", rồi rơi vào nhánh B vì lý do sai.
- **Hook phải dùng `wget`, không phải `curl`.** Plan viết `curl` — sai.

---

## S4a/S4b — Auth hook

Phương pháp: dựng probe (`tests/spike/auth_probe.py`) **từ chối 100% request**. Edge nào vẫn
phục vụ được nội dung nghĩa là edge đó không hỏi hook.

| Edge | Kết quả |
|---|---|
| `:9996 /list` | **401** — có enforce |
| `:9996 /get` | **401** — có enforce |
| `:9996 /get?token=FAKE` | **401** — có enforce |
| `:8889 WHEP` | **401** — có enforce |
| `:8888 HLS` | 302 (cookieCheck) → **401** — có enforce |
| `:9997 control API` | 200 — đã `authHTTPExclude`, đúng ý đồ |

### Nguyên văn body MediaMTX gửi
```json
{"action":"playback","id":null,"ip":"172.25.0.1","password":"","path":"cam-test",
 "protocol":"","query":"path=cam-test&start=2026-07-25T06:08:21.065266Z&duration=5&format=mp4&token=FAKE123",
 "token":"","user":"","userAgent":""}

{"action":"read","id":"4a82...","ip":"172.25.0.1","password":"","path":"cam-test",
 "protocol":"webrtc","query":"token=FAKE123","token":"","user":"","userAgent":"curl/8.17.0"}

{"action":"read","id":"0fa1...","ip":"172.25.0.1","password":"","path":"cam-test",
 "protocol":"hls","query":"token=FAKE123","token":"","user":"","userAgent":"curl/8.17.0"}
```

### Ba điều plan đã sai hoặc thiếu

1. **Trường `token` LUÔN RỖNG** dù URL có `?token=FAKE123`. Trường đó dành cho chế độ JWT
   riêng của MediaMTX, không phải query param. **media-api phải parse token từ chuỗi `query`.**
   Plan viết "Nhận `{user, password, token, ...}`" ngụ ý đọc `token` — sai, và sẽ khiến mọi
   request bị từ chối một cách khó hiểu.
2. **`action` khác nhau theo edge**: `playback` cho `:9996`, `read` cho WebRTC và HLS.
   Signed URL phải ký đúng action, nếu không token live dùng được cho playback và ngược lại.
3. **`protocol`** cho biết edge nào (`webrtc` / `hls` / `""` cho playback) — dùng được để
   siết token theo giao thức.

### Kết luận quan trọng nhất
`:9996` **có** enforce auth hook. Red team lo rằng nếu không, "kho recording lộ hoàn toàn và
mọi tiêu chí P4 vẫn pass vì chúng chỉ test token hợp lệ chạy được". Rủi ro đó **đã được bác bỏ
bằng bằng chứng**, không phải bằng suy luận. **P4 đi nhánh A.**

---

## S6 — PATCH runtime per-path

```
GET  /v3/config/paths/get/cam-test
  → {'record': True, 'recordFormat': 'fmp4', 'recordSegmentDuration': '1m0s', ...}
PATCH /v3/config/paths/patch/cam-test  {"recordSegmentDuration":"30s"}
  → HTTP 200
GET  /v3/config/paths/get/cam-test
  → {'recordSegmentDuration': '30s'}
```
**CÓ.** P3 đổi recording policy qua control API được, không cần ghi file config + reload.

`GET /v3/paths/list` trả `ready`, `readyTime`, `tracks`, `readers`, `bytesReceived` — đủ cho
reconciler P1 và một phần metrics P7.

---

## S7 — Metrics `:9998`

**Có:**
```
paths{name="cam-test",state="ready"} 1
paths_readers{name="cam-test",readerType="",state="ready"} 0     ← viewer count
paths_bytes_received{name="cam-test",state="ready"} 26231274     ← byte counter
rtsp_sessions_inbound_rtp_packets{...} 20771
rtsp_sessions_inbound_rtp_packets_lost{...} 0
rtsp_sessions_inbound_rtp_packets_jitter{...} 13.87
```

**KHÔNG có:** metric FPS. Metric bitrate.

### Hệ quả cho P7 — CLAUDE.md yêu cầu cả FPS lẫn bitrate
- **Bitrate**: tính được từ `rate(paths_bytes_received[1m]) * 8` bằng Prometheus recording rule.
  Không cần code.
- **FPS**: **không suy ra được** từ bất kỳ metric nào ở trên. `inbound_rtp_packets` là gói RTP,
  không phải frame — một frame H264 có thể tách thành nhiều gói. Phải lấy từ nguồn khác:
  ffprobe định kỳ trên segment mới nhất, hoặc parse `tracks2[].codecProps` (chỉ có
  width/height/profile/level — **không có framerate**).

  → **P7 phải tự đo FPS bằng ffprobe sampler.** Đây là việc phát sinh chưa có trong plan.

---

## Phát hiện ngoài danh sách spike

### 1. Quyền file giữa MediaMTX và media-api
Named volume tạo với `root:root`. MediaMTX ghi segment, media-api ffprobe rồi xoá chúng —
nếu khác uid thì **retention fail vĩnh viễn với "permission denied" trên chính file mình cần xoá**.

Đã xử lý: service `init-storage` chown `10001:10001` một lần, cả `mediamtx` lẫn `media-api`
chạy `user: "10001:10001"`. Xác nhận:
```
-rw-r--r-- 1 mediaapi mediaapi 26200310 2026-07-25_06-07-49-652995.mp4
```

### 2. Tên file segment xác nhận nguồn `start_time` + round-trip path (tiêu chí S3)
```
MediaMTX ghi ra:   /media/recordings/cam-test/2026-07-25_06-44-10-231678.mp4
media-api đọc:     -rw-r--r-- 1 mediaapi mediaapi 50321260 .../2026-07-25_06-44-10-231678.mp4
ffprobe sau ToHost: codec_name=h264  width=1280  height=720
                    r_frame_rate=25/1  duration=60.000000  size=50321260
```
Khớp `recordPath: /media/recordings/%path/%Y-%m-%d_%H-%M-%S-%f`, giờ UTC. Đây **là** nguồn
`start_time` cho P3 — nay có bằng chứng round-trip đầy đủ: đường dẫn từ không gian tên MediaMTX
→ `ToHost()` → ffprobe mở được và trả metadata thật.

**Giải luôn khoảng trống FPS của S7:** `ffprobe` cho `r_frame_rate=25/1`. MediaMTX không expose
FPS qua metrics, nhưng P3 vốn đã chạy ffprobe trên mỗi segment — P7 lấy FPS từ đó, không cần
sampler riêng. Chi phí phát sinh gần bằng 0.

### 2b. Nhánh đã chọn
- **P3: nhánh A** (hook `runOnRecordSegmentComplete`), với điều kiện dùng image `-ffmpeg` và
  lệnh `wget`. Reconcile vẫn chạy song song ở cả hai nhánh theo thiết kế P3.
- **P4: nhánh A** (playback server `:9996`), do S4b xác nhận có enforce auth.

### 2c. MediaMTX xác thực với `/internal/auth` bằng cách nào (đo bổ sung)
MediaMTX **không đặt được custom header** khi gọi auth hook — nó chỉ có một tuỳ chọn
`authHTTPAddress`. Câu hỏi: secret nhét vào URL có tới nơi không?

Cấu hình `authHTTPAddress: http://authprobe:9099/auth/SECRET-IN-PATH?s=SECRET-IN-QUERY`,
probe ghi lại:
```
HOOK-CALLED path=/auth/SECRET-IN-PATH?s=SECRET-IN-QUERY
            body={"action":"read","protocol":"hls","path":"cam-test","query":"token=X",...}
HOOK-CALLED path=/auth/SECRET-IN-PATH?s=SECRET-IN-QUERY
            body={"action":"read","protocol":"webrtc",...}
```

**MediaMTX gửi nguyên URL đã cấu hình, gồm cả path segment lẫn query string.** Nên
xác thực được bằng `?s=<INTERNAL_HOOK_SECRET>`, không cần header, không cần proxy.

`api.RequireInternalSecret` nhận secret từ header **hoặc** query param — Caddy dùng
header (`header_up`), MediaMTX dùng query. Header sai + query đúng vẫn bị từ chối, để
một caller cấu hình nhầm không lọt qua âm thầm.

> Lần đo đầu tiên probe không nhận được gì và tôi suýt kết luận MediaMTX không gọi.
> Nguyên nhân thật: HLS trả 302 (cookieCheck) và tôi không follow redirect — auth xảy
> ra ở request sau. Đây đúng là lý do spike phải đo bằng bằng chứng chứ không bằng
> lần thử đầu tiên.

### 3. Topology đổi: media-api chạy container
Host không có Go và không có ffmpeg. media-api chuyển vào container cùng network với MediaMTX.
**Việc này xoá bỏ hoàn toàn finding Critical #1 của red team**: không còn `host.docker.internal`,
không còn lệch không gian tên đường dẫn (`STORAGE_ROOT == STORAGE_CONTAINER_ROOT == /recordings`).
`PathMapper` vẫn giữ vì nhiệm vụ chặn traversal/symlink không đổi.

---

## Chưa trả lời — phải làm trước phase liên quan

| # | Câu | Chặn phase | Vì sao chưa đo được |
|---|---|---|---|
| S2 | Tốc độ 2x/4x làm ở client hay server? | **P4** | Cần browser thật đặt `video.playbackRate` và quan sát giật/desync. Không đo được bằng curl. **Kèm rủi ro mới:** `Accept-Ranges: none` nghĩa là player không tua được kiểu thông thường — S2 phải đo cùng ràng buộc đó |
*(S5 đã được đo bổ sung — xem mục "S5" bên dưới. Chỉ còn S2 treo.)*

---

## S5 — Cơ chế reconnect (đo ở chế độ PULL)

Camera thật được MediaMTX **pull** (`stream_url` là source), không phải push. Lần đo trước dùng
camera giả push nên đo sai chế độ. Lần này dựng `rtsp-origin` (một MediaMTX độc lập) đóng vai
camera, rồi cho MediaMTX chính pull từ đó:

```
POST /v3/config/paths/add/cam-pull
     {"source":"rtsp://rtsp-origin:8554/live","sourceOnDemand":false,"record":false}
→ ready=True  source=rtspSource
```

### Mất nguồn — cadence retry
```
08:46:03 INF [path cam-pull] [RTSP source] started
08:46:03 INF [path cam-pull] stream is available and online, 1 track (H264)
08:46:23 ERR [path cam-pull] [RTSP source] EOF                       ← giết nguồn
08:46:36 ERR [path cam-pull] [RTSP source] dial tcp: ... no such host
08:46:48 ERR [path cam-pull] [RTSP source] dial tcp: ... no such host
08:47:01 ERR [path cam-pull] [RTSP source] dial tcp: ... no such host
→ ready=False
```
Khoảng cách: **~13s, ~12s, ~13s**. Retry đều đặn, không backoff, không bỏ cuộc.

### Khôi phục nguồn
```
PHUC HOI sau 10s (khong restart media-api, khong can thiep)
```

### Kết luận
- **Cơ chế:** MediaMTX có vòng retry sẵn cho RTSP source. Cadence ≈ `readTimeout` (10s) cộng
  thời gian dial ≈ **12–13s**. Phục hồi **~10s** sau khi nguồn sống lại.
- **Không có config key riêng cho retry interval.** Toàn bộ key liên quan ở global config:
  `readTimeout=10s`, `writeTimeout=10s`. Muốn retry nhanh hơn phải giảm `readTimeout`.
- **`sourceOnDemandCloseAfter` KHÔNG phải cơ chế reconnect** — plan cũ ghi vậy là sai. Nó chỉ
  chi phối source *on-demand*, và với `sourceOnDemand: false` thì hoàn toàn vô tác dụng.
- **`ready` là tín hiệu đáng tin** cho reconciler P1: nó lật False khi mất nguồn và True khi
  phục hồi, tự động.

### Ảnh hưởng P1
Tiêu chí "nguồn chết 10 phút → phục hồi trong ≤ N giây" giờ có N cụ thể: **≤ 15s** (10s đo được
+ biên). Debounce 2 tick × 2s của reconciler nằm gọn dưới cadence 12–13s nên không gây flap.

Ghi nhận thêm: `fake-cam` (ffmpeg) **thoát hẳn** khi MediaMTX restart, không tự kết nối lại.
Đó là hành vi của ffmpeg, không phải của MediaMTX — nhưng nó nhắc rằng mọi kết luận về
reconnect phải đo trên đúng chế độ pull.

---

## Câu hỏi còn mở

1. S2 và S5 phải đo trước khi bắt đầu P4 và P1 tương ứng.
2. FPS sampler (phát sinh từ S7) chưa có trong plan — cần thêm vào P7 và ước lượng chi phí.
3. Player playback phải tự quản lý seek do thiếu Range — ảnh hưởng phạm vi P4, chưa ước lượng.
