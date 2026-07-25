---
phase: 2
title: "Live"
status: pending
priority: P1
dependencies: [1]
---

# Phase 2: Live

## Overview
`GET /media/live/{cameraId}` cấp **signed URL có hạn** để browser kết nối WebRTC trực tiếp tới
MediaMTX, HLS fallback. Xây `auth/signed_url.go` — thành phần dùng chung cho P4 và P5.
Đo và chứng minh độ trễ < 1s LAN, khởi tạo < 3s.

## Quyết định phạm vi (2026-07-25)

**Giữ signed URL, hoãn bật auth hook MediaMTX.**

| Làm ở P2 | Hoãn |
|---|---|
| `auth/signed_url.go` (Sign/Verify), `/internal/auth` verify thật, audit persisted, rate limit | `mediamtx.yml` giữ `authMethod: internal` — browser xem live/playback **không cần token** |

Lý do giữ signed URL dù chưa enforce ở MediaMTX:
- `media-files` (Caddy) **vẫn enforce** qua `forward_auth`. Bỏ signed URL thì phải tắt luôn
  `forward_auth`, và toàn bộ snapshot/export thành tải tự do — tái tạo đúng lỗ hổng H-2 đã vá.
- P4 và P5 đều dựng trên `auth/signed_url.go`. Bỏ ở đây sinh ra hai định dạng token phân kỳ.
- Chi phí thấp: ~120 dòng + test. Phần tốn thời gian của P2 là đo latency và dựng player.

**Bật enforcement sau này = sửa 3 dòng** trong `mediamtx.yml` (`authMethod: http` +
`authHTTPAddress` kèm `?s=<secret>` + `authHTTPExclude`). Rủi ro hiện tại được chặn bằng
mọi port bind `127.0.0.1`. **Đây là nợ kỹ thuật có điều kiện, phải trả trước production.**

## Requirements

### Functional
- `GET /media/live/{cameraId}?protocol=webrtc|hls` → `StreamSession{streamId, protocol, url, expiresAt}`.
- URL trỏ thẳng MediaMTX (`MEDIAMTX_PUBLIC_HOST`), không qua media-api.
- TTL ngắn (mặc định 300s, cấu hình được).
- MediaMTX auth hook gọi `POST :8081/internal/auth` validate token.
- Ghi `stream_sessions` + **audit persisted** vào `signed_url_audits` (**mở rộng #7**).
- Camera chưa đăng ký → 404. Camera offline → 409.
  <!-- Updated: Validation Session 1 - JWT tối giản, không còn 403 -->
  **Không có 403** — JWT tối giản, mọi token hợp lệ gọi được mọi camera (xem `plan.md`).

### Non-functional
- **Độ trễ glass-to-glass < 1s** LAN với WebRTC. **Khởi tạo < 3s** tới frame đầu.
  ⚠️ **Chưa có camera thật** (Validation Session 1). Đo với nguồn ffmpeg loop cho ra **sàn tham
  chiếu** — nó bỏ qua encoder camera, GOP thật, và jitter mạng, tức là số đo sẽ **lạc quan hơn
  thực tế**. Không được đánh dấu Done đạt dựa trên số này; ghi trong report là "đo với nguồn giả".
- Không log token — kể cả trong body `/internal/auth` mà media-api nhận.

## Architecture

### Signed URL
```
token   = base64url(payload) + "." + base64url(HMAC-SHA256(SIGNING_SECRET, payload))
payload = { "p":"<path>", "a":"read|playback|download", "exp":<unix>, "s":"<streamId>" }
```
- WebRTC: `https://{MEDIAMTX_PUBLIC_HOST}:8889/{path}/whep?token={token}`
- HLS:    `https://{MEDIAMTX_PUBLIC_HOST}:8888/{path}/index.m3u8?token={token}`

**Bỏ trường `n` (nonce)** khỏi payload. Plan cũ khai `n` nhưng verify không bao giờ đọc nó, và
lại liệt kê test "nonce trùng" — một test cho hành vi không tồn tại. Chống replay dùng
`streamId` + TTL ngắn, không dùng nonce giả.

**Không bind IP.** Client mobile/NAT đổi IP giữa chừng, và hook có thể báo IP proxy. Thay vào đó
`/internal/auth` tra `streamId` trong `stream_sessions` → **revoke được** bằng cách set state.

### `POST :8081/internal/auth`
- Yêu cầu secret (constant-time compare). Thiếu/sai → 401 + rate limit.
  <!-- Updated: P0 spike - MediaMTX khong dat duoc custom header -->
  **Hai đường vào, vì hai caller có khả năng khác nhau** (đo ở spike P0):

  | Caller | Cách gửi secret |
  |---|---|
  | Caddy (`media-files`) | header `X-Internal-Secret` qua `header_up` |
  | MediaMTX | query param `?s=<secret>` nhúng trong `authHTTPAddress` — MediaMTX **không đặt được custom header**, nhưng gửi nguyên URL đã cấu hình gồm cả query |

  `api.RequireInternalSecret` đã hỗ trợ cả hai. Header sai + query đúng vẫn bị từ chối.
- Nhận payload MediaMTX gửi — **hình dạng chính xác lấy từ spike S4a**, không đoán.
- Verify: HMAC (constant-time) → `exp` → `path` khớp → `action` khớp → tra `streamId` trong
  `stream_sessions`, state phải ∈ {`initializing`,`online`}, `expires_at` chưa qua.
- Middleware redact `token` khỏi mọi log của route này.

**Bind:** `:8081` bind `0.0.0.0` (bắt buộc — container không tới được host loopback, xem
`plan.md` "Hợp đồng topology"). An toàn dựa vào `X-Internal-Secret` + rate limit, **không**
dựa vào network binding. Plan cũ ghi "bind loopback" — bất khả thi với topology đã chọn.

### Rate limit (dời từ P7 lên đây)
`/internal/auth` là oracle kiểm tra token. Không rate limit thì nó thành công cụ brute-force.
Rate limit theo IP nguồn trên `/internal/*` và trên `/media/live`, `/media/playback`.

### Token trong log — giới hạn thật
Token nằm trong query string, nên nó **sẽ** xuất hiện ở: access log MediaMTX, history browser,
`Referer` từ trang test. "Không log token" chỉ enforce được ở media-api.
- `deploy/mediamtx.yml`: tắt request logging hoặc cấu hình strip param `token`.
- Rủi ro còn lại được ghi nhận công khai, không giả vờ đã giải quyết: TTL ngắn + revoke qua
  `streamId` là biện pháp thật.

### Internal reader cho MediaMTX
Bật `authMethod: http` khiến **mọi** reader bị chặn, kể cả ffmpeg của chính media-api (P5 snapshot).
`authHTTPExclude` chỉ loại trừ publish nội bộ. Giải pháp: media-api **tự ký token `read` TTL 30s**
cho các lần ffmpeg gọi RTSP của chính nó. Không nới `authHTTPExclude` cho `rtsp` read — nới là
mở lại raw RTSP pull cho cả mạng.

### HLS fallback
Client tự chọn `?protocol=hls` khi WebRTC fail. Server không đoán network của browser.

## Related Code Files
- Create: `auth/signed_url.go`, `auth/internal_secret.go`
- Create: `api/live_handler.go`, `api/internal_auth_handler.go`, `api/middleware_ratelimit.go`
- Create: `live/session.go`, `stream/session.go` (dùng chung với playback)
- Create: `internal/audit/audit.go`, `metadata/audits_repo.go`
- Create: `migrations/0003_signed_url_audits.sql`
- Create: `metadata/stream_sessions_repo.go` (`Create`, `GetByID`, `Expire`)
- Modify: `deploy/mediamtx.yml` (`authMethod: http`, `authHTTPAddress`, `authHTTPExclude` chỉ publish)
- Create: `tests/live_integration_test.go`, `tests/manual/live-test.html`
- Create: `plans/reports/measurement-260725-live-latency-report.md`

## Implementation Steps
1. `auth/signed_url.go` + unit test: hết hạn, sai chữ ký, sai path, sai action, token cắt cụt,
   `streamId` không tồn tại, `streamId` đã revoke. (**Không** có test nonce.)
2. `auth/internal_secret.go` + `middleware_internal_secret` + rate limit.
3. `api/internal_auth_handler.go` — hình dạng payload theo S4a.
4. `deploy/mediamtx.yml` — auth hook trỏ `host.docker.internal:8081`.
5. `signed_url_audits` + `internal/audit`.
6. `live/session.go` + `api/live_handler.go` — verify JWT → camera tồn tại → online → cấp token
   (ký kèm `cameraId`) → ghi `stream_sessions` + audit.
7. Self-signed read token cho ffmpeg nội bộ (P5 dùng lại).
8. Trang test đo latency; đo và ghi report.
9. Integration test.

## Success Criteria
- [ ] `GET /media/live/{id}` trả URL trỏ MediaMTX host, `expiresAt` đúng TTL.
- [ ] Browser mở URL → xem được live WebRTC.
- [ ] Token sửa 1 ký tự → 401 từ auth hook. Token quá `exp` → 401.
- [ ] Token camera A dùng cho camera B → 401.
- [ ] **Revoke**: set `stream_sessions.state='offline'` → token đang còn hạn bị từ chối ngay.
- [ ] `/internal/auth` thiếu `X-Internal-Secret` → 401.
- [ ] Brute-force `/internal/auth` → bị rate limit.
- [ ] **Đo được** latency với nguồn ffmpeg loop, có số cụ thể trong report, **kèm nhãn "nguồn giả
      — sàn tham chiếu, chưa nghiệm thu"**. Đạt <1s ở đây là điều kiện cần, không phải điều kiện đủ.
- [ ] **Đo được** tới frame đầu, cùng nhãn trên.
- [ ] `?protocol=hls` phát được khi chặn UDP.
- [ ] Camera offline → 409. Camera chưa đăng ký → 404.
- [ ] Mỗi lần cấp có row trong `signed_url_audits`; grep log không thấy token.
- [ ] Access log MediaMTX không chứa `token=` (hoặc logging đã tắt).

## Risk Assessment
- **S4a cho hình dạng payload khác dự đoán** → sửa handler, chi phí thấp vì đã có bằng chứng.
  Nếu query string không được forward → fallback token-in-path.
- **Latency > 1s** → kiểm theo thứ tự: GOP/keyframe interval của camera, transcode ngoài ý muốn,
  buffer client. Nếu camera ép GOP 4s thì không thể đạt <1s — giới hạn phần cứng, **phải báo lại**.
- **Đo với nguồn giả rồi tuyên bố đạt** → rủi ro lớn nhất của phase này. Nguồn ffmpeg loop cho
  số đẹp một cách giả tạo. Khi có camera thật, GOP và encoder latency có thể một mình đẩy quá 1s.
  Tiêu chí đã ghi nhãn để chặn việc này.
- **Replay trong TTL** → giảm thiểu bằng TTL 300s + revoke qua `streamId`. Không loại bỏ hoàn
  toàn; ghi nhận công khai.
- **`X-Internal-Secret` rò rỉ** → toàn bộ `/internal/*` mở. Secret riêng, không dùng chung
  `SIGNING_SECRET`; xoay được mà không ảnh hưởng URL đã cấp.
