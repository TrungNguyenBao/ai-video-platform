# Từ điển thuật ngữ & công nghệ — ai-video-platform (Media Plane)

Dành cho team khác (Control Plane, AI, frontend, vận hành) đọc để hiểu repo này
đang nói về cái gì. Không cần biết Go.

Cập nhật: 2026-07-26. Nguồn sự thật của hợp đồng vẫn là `openapi-media.yaml`
và `migrations/`; tài liệu này chỉ giải nghĩa.

---

## 1. Repo này là gì, và KHÔNG là gì

**Là:** hạ tầng video dùng chung. Nhận luồng từ camera, cho xem trực tiếp, ghi
lại, phát lại, chụp ảnh, xuất file MP4, dọn dữ liệu hết hạn.

**Không là:** không có AI/detection/counting, không dashboard, không quản lý
người dùng, không logic nghiệp vụ. Những thứ đó nằm ở Control Plane hoặc platform
AI. Repo này chỉ phát **sự kiện hạ tầng** (stream lên/xuống, recording xong…).

Một câu để nhớ: **media plane vận chuyển và lưu byte; control plane quyết định ai
được xem gì.**

---

## 2. Hai mặt phẳng (plane)

| Thuật ngữ | Nghĩa trong dự án |
|---|---|
| **Control Plane** | Hệ thống nghiệp vụ (repo khác). Nó ký JWT, gọi REST API của media plane, hiển thị UI. Là **client duy nhất** của REST API này. |
| **Media Plane** | Chính repo này (`media-api` + MediaMTX + Postgres + `media-files`). |
| **Data path / byte-flow** | Đường đi của byte video. Browser nối **thẳng** tới MediaMTX (live/playback) hoặc `media-files` (ảnh/MP4). Byte **không bao giờ** đi qua `media-api`. |

Vì sao tách: một API service Go mà phải đẩy 6 luồng video sẽ trở thành nút cổ
chai và điểm chết chung. Nó chỉ cấp **URL có chữ ký**, còn byte đi đường riêng.

---

## 3. Thuật ngữ miền video

| Thuật ngữ | Giải thích |
|---|---|
| **Ingest** | Việc kéo (pull) luồng RTSP từ camera vào gateway. Một camera chỉ được có **một** kết nối tới gateway. |
| **Live** | Xem trực tiếp, độ trễ mục tiêu < 1s trong LAN. |
| **Playback** | Xem lại từ file đã ghi, có timeline/seek/tua 2x–4x. |
| **Segment** | Một mẩu file recording. MediaMTX cắt luồng liên tục thành từng file (POC: 60s, production: 10 phút). Mỗi segment đóng lại → sinh 1 dòng trong bảng `recordings`. |
| **Continuous recording** | Ghi liên tục 24/7. |
| **Event recording** | Clip quanh một sự kiện. Ở đây clip được **cắt ra từ segment continuous**, không mở kết nối RTSP thứ hai — nếu không sẽ mất luôn phần *trước* sự kiện (pre-roll). |
| **Pre-roll / post-roll** | Số giây lấy thêm trước/sau mốc sự kiện. |
| **Snapshot** | Ảnh JPEG chụp từ live hoặc playback. |
| **Export** | Job bất đồng bộ ghép/cắt ra một file MP4 để tải về. |
| **Retention** | Chính sách giữ dữ liệu bao lâu (7/15/30 ngày). Job dọn dẹp xoá file quá hạn. |
| **Timeline** | Dải thời gian có dữ liệu của một camera, dùng để tua. Ghép từ các segment liền nhau. |

---

## 4. Công nghệ đang dùng

### Giao thức truyền hình ảnh

| Tên | Là gì | Dùng ở đâu |
|---|---|---|
| **RTSP** | Giao thức camera IP dùng để phát luồng. | Camera → MediaMTX (ingest). |
| **WebRTC** | Truyền media thời gian thực trong trình duyệt, độ trễ dưới 1 giây. | Live, **ưu tiên số 1**. Cổng 8889. |
| **WHEP** | Chuẩn "bắt tay" HTTP để bắt đầu xem một luồng WebRTC. | Cách browser mở live. |
| **HLS** | Chia video thành các mẩu nhỏ tải qua HTTP. Bền hơn WebRTC nhưng trễ hơn. | Live **fallback**. Cổng 8888. Bản `lowLatency` đang bật. |
| **fMP4** | Định dạng MP4 phân mảnh — ghi được liên tục, đọc được khi chưa đóng file. | Định dạng file recording. |
| **H.264 / codec** | Chuẩn nén video camera phát ra. Đổi codec giữa chừng sẽ phá việc ghép file khi export. | Ghi lại trong cột `codec` mỗi segment. |
| **GOP** | Khoảng cách giữa hai khung hình "đầy đủ" (keyframe). GOP dài → tua và cắt clip kém chính xác. | Ảnh hưởng độ trễ live và độ chính xác cắt clip. |

### Thành phần hệ thống

| Thành phần | Vai trò |
|---|---|
| **MediaMTX** (`bluenviron/mediamtx:1.19.3-ffmpeg`) | Media gateway. Kéo RTSP từ camera, phát lại ra WebRTC/HLS, ghi segment xuống đĩa, phục vụ playback. Điều khiển qua **control API** (cổng 9997). Bản `-ffmpeg` được chọn vì bản mặc định không có shell/wget nên không chạy được hook. |
| **media-api** (Go 1.23) | Service của repo này. Cấp signed URL, giữ metadata, điều khiển MediaMTX, phát WebSocket event. **Không serve byte.** |
| **PostgreSQL 16** | Chỉ lưu **metadata + đường dẫn file**. Không bao giờ lưu byte video/ảnh. Chạy ở **UTC**. |
| **media-files** (Caddy) | Web server nhỏ chỉ để phục vụ byte snapshot/export (cổng 8890). Chỉ mount hai nhánh `snapshots/` và `exports/` — cây `recordings/` không nằm trong phạm vi phục vụ. |
| **ffmpeg / ffprobe** | `ffprobe` đọc metadata thật của file (thời lượng, codec, độ phân giải, FPS); `ffmpeg` cắt clip và export. Mọi lần chạy đều có **timeout bắt buộc** — một tiến trình treo giữ file descriptor và slot worker. |
| **Docker Compose** | Toàn bộ stack chạy container, kể cả `media-api`, để không còn ranh giới host/container làm gãy hook và đường dẫn file. |
| **Prometheus** | Chuẩn thu thập metric (FPS, bitrate, latency, dung lượng đĩa, số phiên xem). Phase 7. |

### Bảo mật & giao tiếp

| Thuật ngữ | Giải thích |
|---|---|
| **JWT (RS256)** | Vé do Control Plane ký bằng khoá riêng; media-api xác minh bằng khoá công khai. Kiểm cả `exp` (hạn), `iss` (người phát hành), `aud` (đối tượng nhận). |
| **Signed URL** | URL kèm chữ ký và hạn dùng, ví dụ `...?token=...`. Trong token có **`cameraId` và `action`**, nên token của camera A không xem được camera B, và token live không dùng được cho playback. TTL mặc định **5 phút**. |
| **HMAC** | Thuật toán ký signed URL bằng bí mật chung (`SIGNING_SECRET`). Khác với JWT ở chỗ không cần cặp khoá. |
| **Session / `streamId`** | Mỗi lần cấp quyền xem tạo một phiên trong `stream_sessions`. **Thu hồi phiên = vô hiệu token ngay**, không cần chờ hết hạn. |
| **Audit cấp phát** | Mỗi lần cấp signed URL ghi một dòng vào `signed_url_audits` (ai, camera nào, lúc nào). **Không bao giờ log chính token.** |
| **Auth hook** | Cơ chế MediaMTX gọi ngược về `media-api` (`POST /internal/auth`) để hỏi "request này được phép không" trước khi cho xem. |
| **`X-Internal-Secret`** | Bí mật chung bảo vệ nhóm endpoint `/internal/*`. Cần vì listener nội bộ phải mở cho container khác gọi tới, nên không thể dựa vào "chỉ mạng nội bộ". |
| **SSRF** | Kiểu tấn công bắt hệ thống tự gọi vào địa chỉ nội bộ. Ở đây chặn bằng cách kiểm `streamUrl` (cấm loopback, link-local `169.254.169.254`, IP dạng thập phân/bát phân…). |
| **Path traversal** | Dùng `../` để thoát khỏi thư mục cho phép. Chặn bằng `PathMapper` + kiểm tên segment bằng khuôn cố định. |
| **WebSocket event** | Kênh `GET /media/ws` phát sự kiện hạ tầng: `stream.online/offline`, `recording.started/finished`, `export.completed`, `snapshot.created`. |

---

## 5. Quy ước riêng của repo (hay gây hiểu nhầm nhất)

| Quy ước | Vì sao tồn tại |
|---|---|
| **`ext_id`** | `cameraId` trong URL là **id của Control Plane**, không phải UUID trong DB media. |
| **Tiền tố `mp_`** | Mọi MediaMTX path do media-api tạo đều tên `mp_<ext_id>`. Nhờ đó biết path nào của mình mà không cần lưu trạng thái — và không bao giờ xoá nhầm path do người khác cấu hình. |
| **`file_path` theo không gian tên container** | Ví dụ `/media/recordings/mp_cam-001/2026-07-25_06-44-10-231678.mp4`. Mọi thao tác file phải đi qua `PathMapper` để kiểm nằm trong kho lưu trữ. |
| **`start_time` đọc từ TÊN FILE** | ffprobe cho thời lượng, `os.Stat` cho dung lượng — không cái nào cho **thời điểm bắt đầu**. Tên file (`%Y-%m-%d_%H-%M-%S-%f`) là nguồn duy nhất, và được đối chiếu với `mtime`; lệch > 60s thì **từ chối ingest**. |
| **UTC ở mọi nơi** | Container, service Go, Postgres đều UTC. Lệch 7 tiếng (giờ VN) nghĩa là `expires_at` sai 7 tiếng và retention **xoá dữ liệu sớm** — mất không hồi phục. |
| **`metadata_state`: `provisional` → `confirmed`** | Quan sát đầu tiên có thể sai (đọc file đang ghi). `provisional` được phép sửa; `confirmed` (file đã đóng) thì khoá lại. |
| **`expires_at` tính lúc ghi, tính lại khi đổi policy** | Siết retention 30→7 ngày phải áp cho cả dữ liệu cũ, nếu không đĩa không hề được giải phóng. |
| **Ý định vs thực tế của storage** | `recording_policies.storage_type` = **ý định** (có thể là `s3`); `recordings.storage_type` = **thực tế** (MVP luôn `local`). Trộn hai cái là để người vận hành tưởng dữ liệu đã ở S3 và không backup ổ POC. |
| **Reconciler** | Vòng lặp 2 giây so DB với MediaMTX rồi sửa chênh lệch (tạo path thiếu, đổi nguồn, bật/tắt cờ ghi). Đọc DB lỗi thì **bỏ nguyên chu kỳ** — không bao giờ suy ra "cần xoá" từ dữ liệu đọc hụt. |
| **Idempotent** | Gọi lại nhiều lần cho cùng kết quả, không nhân bản. Áp cho đăng ký camera, ingest segment, và xoá file khi retention chạy. |

---

## 6. Kiến trúc & cổng

```
Control Plane ──JWT──> media-api :8080 /media/*        (REST, chỉ metadata + URL)
                       media-api :8081 /internal/*     (hook nội bộ + health + metrics)
                                  │
                    ┌─────────────┼──────────────┬──────────────┐
                 gateway/      metadata/     websocket/      export/
                MediaMTX      PostgreSQL     event hub       ffmpeg
                 API :9997       (UTC)
                                  │
Camera ─RTSP──> MediaMTX :8889 WebRTC ◄──── Browser (signed URL)
                         :8888 HLS    ◄──── Browser
                         :9996 playback◄──── Browser
                         ghi fMP4 ──> /media/recordings/...
                media-files :8890    ◄──── Browser (JPEG snapshot, MP4 export)
```

| Cổng | Service | Ai được chạm |
|---|---|---|
| 8080 | media-api public | Control Plane (JWT) |
| 8081 | media-api internal | MediaMTX, Caddy, giám sát — **không publish ra ngoài** |
| 8554 | MediaMTX RTSP | camera / test |
| 8888 / 8889 | HLS / WebRTC | browser, bằng signed URL |
| 8890 | media-files | browser, bằng signed URL |
| 9996 | MediaMTX playback | browser, bằng signed URL |
| 9997 / 9998 | MediaMTX control API / metrics | **chỉ nội bộ, không bao giờ expose** |

Hiện tại mọi cổng bind `127.0.0.1` vì auth hook chưa bật.

---

## 7. Vòng đời một segment recording

1. Control Plane gọi `PUT /media/cameras/{cameraId}` → camera vào DB, kèm policy
   mặc định **continuous, giữ 7 ngày**.
2. Reconciler tạo MediaMTX path `mp_<cameraId>`, bật cờ ghi theo policy.
3. MediaMTX kéo RTSP, ghi file `fMP4` theo từng segment.
4. Segment đóng → media-api biết qua **hook** (MediaMTX gọi về) hoặc qua **quét
   lại** (chống mất hook khi service vừa restart).
5. media-api chạy `ffprobe`, đọc `start_time` từ tên file, đối chiếu `mtime`,
   tính `expires_at`, ghi một dòng `recordings`.
6. Phát WebSocket `recording.finished`.
7. Quá hạn → retention job xoá file, ghi lại kết quả/lỗi xoá.

---

## 8. Từ điển nhanh Anh–Việt

| EN | VI |
|---|---|
| ingest | thu nhận luồng vào |
| gateway | cổng trung chuyển media |
| segment | mẩu file ghi |
| retention | thời hạn lưu trữ |
| reconcile | đối chiếu và sửa chênh lệch |
| idempotent | gọi lại không đổi kết quả |
| signed URL | URL có chữ ký, có hạn |
| revoke | thu hồi |
| provisional / confirmed | tạm ghi nhận / đã chốt |
| soft delete | xoá mềm (giữ metadata, bỏ file) |
| fail closed | lỗi thì từ chối, không cho qua |
| preflight | kiểm tra trước khi khởi động |

---

## 9. Câu hỏi hay gặp

**Tại sao browser không tải video qua API cho gọn?**
Vì API service sẽ thành nút cổ chai và điểm chết chung của cả 6 camera. Nó chỉ
cấp URL; byte đi thẳng từ MediaMTX/Caddy.

**Vậy ai chặn người lạ xem camera?**
Signed URL có hạn 5 phút, trong chữ ký gắn `cameraId` + `action`. Media edge hỏi
lại `media-api` qua auth hook trước khi cho xem.

**Hiện tại đã an toàn chưa?**
Chưa đủ cho production. Auth hook đang **tắt** ở POC; JWT chưa có phạm vi camera
(bất kỳ JWT hợp lệ nào cũng gọi được mọi camera). Cả hai đều là nợ kỹ thuật đã
ghi nhận trong `plans/260725-0802-media-plane-mvp/plan.md`.

**Vì sao mọi thứ phải UTC?**
Lệch múi giờ làm `expires_at` sai đúng bằng độ lệch, và retention sẽ xoá dữ liệu
sớm 7 tiếng. Đây là loại lỗi không hồi phục được.

**Quy mô hiện tại?**
POC **6 camera**.
