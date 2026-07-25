---
phase: 4
title: "Playback"
status: pending
priority: P1
dependencies: [0, 2, 3]
---

# Phase 4: Playback

## Overview
`GET /media/playback` cấp signed URL phát lại theo khoảng thời gian: timeline, seek, tốc độ
1x/2x/4x, jump-to-event. **Kiến trúc do spike P0 (S1, S2, S4b) quyết định** — 3 nhánh.

> **Phụ thuộc P2**, không chỉ P0+P3. Phase này sửa `auth/signed_url.go` và dùng toàn bộ mô hình
> `/internal/auth` do P2 xây. Bắt đầu P4 trước P2 sẽ dẫn tới hai định dạng token phân kỳ.

## Requirements

### Functional
- `GET /media/playback?cameraId&startTime&endTime` → `StreamSession{streamId, protocol, url, expiresAt}`.
- Timeline: dùng `GET /media/recordings?cameraId&from&to&merge=true` (P3) — **không** thêm
  endpoint `/playback/timeline`. `/recordings` đã trả `startTime`/`endTime` mỗi segment; gộp
  khoảng liền kề là một tham số, không đáng một API surface mới với auth path riêng.
- Seek tới thời điểm bất kỳ; tốc độ 1x/2x/4x; jump-to-event.
- Byte đi thẳng browser ⇄ MediaMTX. Khoảng không có recording → 404 kèm khoảng khả dụng.

### Bắt buộc: lọc `deleted_at`
`deleted_at IS NULL` phải là **mặc định ở tầng repository** (`metadata/recordings_repo.go`),
không phải điều kiện nhớ-thì-thêm ở từng query. Nếu chỉ `GET /recordings` lọc, timeline sẽ hiển
thị 30 ngày phủ sóng trong khi chỉ còn 7 ngày byte, và playback cấp URL cho segment đã bị xóa.

## Architecture — 3 nhánh, chọn theo spike report P0

> **Ghi nhánh đã chọn vào đây trước khi viết code**, kèm dẫn chiếu spike report.

### Nhánh A — playback server MediaMTX đủ dùng (S1 = có **và** S4b = có auth)
- `https://{HOST}:9996/get?path={path}&start={rfc3339}&duration={sec}&format=mp4&token={t}`
- Tốc độ 2x/4x = client-side `video.playbackRate` trên MP4. Không tốn CPU server.
- Seek = HTTP Range hoặc gọi lại `/get` với `start` mới.
- Chi phí thấp nhất.

**Nhánh A chỉ hợp lệ khi S4b xác nhận `:9996` enforce auth hook.** Nếu S4b cho thấy `:9996`
không gọi hook hoặc bỏ qua query param, thì token chỉ là trang trí: ai đoán được tên path và
một timestamp là tải được recording bất kỳ của camera bất kỳ. Trường hợp đó **bắt buộc nhánh B**,
bất kể S1/S2 tốt đến đâu.

### Nhánh B — tự sinh HLS VOD
- media-api sinh `.m3u8` VOD từ row `recordings` trong khoảng, `#EXT-X-DISCONTINUITY` ở lỗ hổng.
- Segment byte serve bởi **`media-files`** (Caddy, dựng ở P0) với `forward_auth` →
  `/internal/auth`. media-api chỉ sinh playlist text — không vi phạm ranh giới byte.
- Tốc độ 2x/4x = `playbackRate` trên HLS.js. Seek = HLS VOD native.
- Cần mount namespace `recordings/` cho `media-files` (P0 mặc định chỉ mount `snapshots/`,
  `exports/`) — **mở rộng cấu hình P0, ghi rõ khi chọn nhánh này**.

### Nhánh C — transcode theo yêu cầu
- ffmpeg `setpts=PTS/2`. **Tốn CPU nghiêm trọng.**
- Chỉ dùng khi A và B đều fail. **Phải đo CPU trước khi cam kết** và công bố giới hạn số phiên
  playback đồng thời, thay vì âm thầm để nó chậm.

### Chống race với retention
Retention (P6) có thể xóa segment ngay sau khi URL được cấp: `GET /playback` validate khoảng →
cấp URL TTL 300s → 20 giây sau retention xóa → browser nhận 404 byte, player treo.
- P6 có **grace period** (xem phase-06) không xóa row vừa hết hạn trong `max(TTL playback, giới
  hạn export)`.
- P4 chọn segment với `deleted_at IS NULL` và trả 404 sớm nếu khoảng đã bị thu hồi một phần.

## Related Code Files
- Create: `playback/session.go`
- Create: `playback/hls_vod.go` (chỉ nhánh B), `playback/transcode.go` (chỉ nhánh C)
- Create: `api/playback_handler.go`
- Modify: `auth/signed_url.go` (action `playback`, ràng buộc `cameraId` + khoảng vào payload)
- Modify: `metadata/recordings_repo.go` (`ListInRange`, `MergeContiguous`, mặc định `deleted_at IS NULL`)
- Modify: `deploy/mediamtx.yml` (bật playback server — nhánh A) hoặc `deploy/Caddyfile` (nhánh B)
- Create: `tests/playback_integration_test.go`, `tests/manual/playback-test.html`

## Implementation Steps
1. **Đọc spike report P0, chọn nhánh, ghi quyết định + dẫn chiếu vào đầu file này.**
2. `metadata/recordings_repo.go`: `deleted_at IS NULL` thành mặc định tầng repo; `MergeContiguous`.
3. `playback/session.go`: validate khoảng có recording → cấp token gắn `cameraId` + `start`/`end`.
4. Implement nhánh đã chọn.
5. Trang test: timeline, seek, nút 1x/2x/4x.
6. Test qua ranh giới segment và qua lỗ hổng recording.

## Success Criteria
- [ ] Nhánh đã chọn ghi rõ trong file này, có dẫn chiếu spike report.
- [ ] `GET /media/playback` khoảng có recording → URL phát được.
- [ ] Khoảng không có recording → 404 + thông tin khoảng khả dụng.
<!-- Updated: Validation Session 1 - JWT tối giản, không còn 403; camera-scoping chỉ ở signed URL -->
- [ ] Phát liền mạch qua ≥ 3 ranh giới segment, không giật/nhảy giây.
- [ ] Seek tới giữa khoảng chính xác ±1s.
- [ ] 1x/2x/4x hoạt động, **đo được**: 2x phát 60s nội dung trong ~30s.
- [ ] Jump-to-event: truyền timestamp → bắt đầu đúng chỗ.
- [ ] Timeline (`merge=true`) phản ánh đúng lỗ hổng khi camera từng offline.
- [ ] **Edge enforcement (nhánh A)**: `curl :9996/get?path=cam-001&...` **không token** → 401.
      Với token camera B → 401. Đây là criterion bắt buộc, không phải chỉ test token hợp lệ chạy được.
- [ ] Token playback không dùng được ngoài khoảng đã cấp.
- [ ] **Row đã soft-delete không xuất hiện** trong timeline lẫn trong session issuance.
- [ ] (Nhánh C) Có số đo CPU + giới hạn phiên đồng thời ghi rõ trong report.

## Risk Assessment
- **Phase rủi ro nhất của MVP.** Nhánh C tăng chi phí nhiều lần và có thể không kham nổi 6
  camera. Spike P0 tồn tại chính vì lý do này — **không được bỏ qua**.
- **S4b là điểm chết**: nếu `:9996` không auth mà vẫn chọn nhánh A, sản phẩm ship ra là một kho
  recording không xác thực. Criterion "không token → 401" phải chạy thật, không suy luận.
- **Lỗ hổng recording bị bỏ quên** → player treo. Test bắt buộc có kịch bản camera offline giữa
  khoảng playback.
- **Codec không đồng nhất giữa segment** → nối fail ở nhánh B. P3 đã ghi nhận codec mỗi segment.
- **Race với retention** → grace period P6 + kiểm tra `deleted_at` ở tầng repo.
