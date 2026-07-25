---
phase: 5
title: "Snapshot & Export"
status: pending
priority: P2
dependencies: [2, 3]
---

# Phase 5: Snapshot & Export

## Overview
Snapshot JPEG từ live hoặc playback, export MP4 bất đồng bộ có trạng thái job. Byte phục vụ bởi
`media-files` (Caddy, dựng ở P0), không phải media-api.

## Requirements

### Functional — Snapshot
- `POST /media/snapshot {cameraId, atTimestamp?, watermark?}` → 201 `Snapshot`.
- `atTimestamp = null` → chụp từ **live** (`source='live'`); có giá trị → từ **recording**
  (`source='playback'`), không có recording → 404.
- `watermark: true` → text watermark, nội dung từ env.
- `GET /media/snapshots?cameraId` → metadata + signed URL.
- Đồng bộ, ≤ 3s.

### Functional — Export
- `POST /media/export {cameraId, startTime, endTime, format, watermark}` → **202** `ExportJob`.
- `GET /media/export/{jobId}` → trạng thái; `completed` kèm `url`, `failed` kèm `error`.
- Giới hạn khoảng export mặc định 2 giờ → vượt trả **400**.
- WS: `snapshot.created`, `export.completed`.

### Authorization
<!-- Updated: Validation Session 1 - JWT tối giản, không còn 403 -->
Không có bước authz theo camera (JWT tối giản — xem `plan.md`). Camera-scoping chỉ tồn tại ở
**signed URL** với action `download`: token của snapshot/export này không tải được file khác.

## Architecture

### Server byte — `media-files`
`storage.Backend` không còn `SignedURL` (P3 cắt xuống 3 method) — ký URL là việc của
`auth/signed_url.go`. URL trả về trỏ `MEDIA_FILES_PUBLIC_HOST:8890`, Caddy `forward_auth` về
`/internal/auth` với action `download`.

Namespace phục vụ **chỉ** `snapshots/` và `exports/`. Cây `recordings/` **không** được mount vào
`media-files` (trừ khi P4 chọn nhánh B, và khi đó phải ghi rõ). Không autoindex. Không có bước
này thì ai đó sẽ dựng nginx trên `STORAGE_ROOT` để URL resolve, và toàn bộ kho recording của
6 camera thành tải-tự-do.

### Snapshot từ live — vẫn 1 kết nối/camera
`ffmpeg -rtsp_transport tcp -i rtsp://mediamtx/{path} -frames:v 1 out.jpg` — đọc qua **MediaMTX**,
không kết nối thẳng camera.

Nhưng P2 bật `authMethod: http` chặn **mọi** reader, kể cả ffmpeg của chính media-api. Dùng
**self-signed read token TTL 30s** (cơ chế xây ở P2), **không** nới `authHTTPExclude` cho `rtsp`
read — nới là mở lại raw RTSP pull cho cả mạng.

### Export job queue — một worker, không có máy móc multi-worker
MVP chạy **1 worker** (ffmpeg tốn CPU, chạy song song sẽ rớt frame recording). Vì vậy **không**
cần `worker_id`, `heartbeat_at`, reaper định kỳ, hay fencing token — toàn bộ migration
`export_worker` bị cắt. Với 1 worker, job mồ côi giải quyết bằng một câu lúc khởi động:

```sql
UPDATE exports SET job_status='failed', error='worker restarted', updated_at=now()
WHERE job_status='processing';
```

Claim job giữ `SKIP LOCKED` (một mệnh đề, không tốn gì, an toàn nếu sau này thêm worker):
```sql
UPDATE exports SET job_status='processing', updated_at=now()
WHERE id = (SELECT id FROM exports WHERE job_status='queued'
            ORDER BY created_at FOR UPDATE SKIP LOCKED LIMIT 1)
RETURNING *;
```

### Concat + verify
ffmpeg concat demuxer, `-c copy` khi codec đồng nhất; re-encode khi có watermark hoặc codec lệch
(P3 ghi nhận codec mỗi segment). **Verify output bằng ffprobe trước khi đánh dấu `completed`** —
`-c copy` trên segment lệch codec sinh file hỏng câm lặng.

### Race với retention
Export 2 giờ chạy ~6 phút; retention tick 15 phút có thể xóa segment đầu giữa chừng.
- P6 có grace period phủ `EXPORT_MAX_DURATION`.
- Worker **re-validate sự tồn tại của từng segment ngay trước khi concat**, thiếu → fail với
  error phân biệt được: `retention_deleted`, không phải lỗi ffmpeg mơ hồ.

### `expires_at` cho export/snapshot (**mở rộng #9**)
`schema-media.sql` không có cột thu hồi cho hai bảng này. Export MP4 hàng trăm MB không có hạn
sẽ lấp đầy disk. Migration `0005_export_snapshot_expiry.sql` thêm `expires_at` cho cả hai; P6 dọn.

### ffmpeg timeout
`internal/ffmpeg` đã tạo ở **P3** với `exec.CommandContext` + timeout bắt buộc. P5 dùng lại,
không tự spawn.

## Related Code Files
- Create: `snapshot/capture.go`, `snapshot/watermark.go`
- Create: `export/job.go`, `export/worker.go`, `export/concat.go`
- Create: `api/snapshot_handler.go`, `api/export_handler.go`
- Create: `metadata/snapshots_repo.go`, `metadata/exports_repo.go`
- Create: `migrations/0005_export_snapshot_expiry.sql` (`exports.expires_at`, `snapshots.expires_at`)
- Modify: `auth/signed_url.go` (action `download`), `deploy/Caddyfile`, `websocket/events.go`
- Create: `tests/snapshot_export_integration_test.go`

## Implementation Steps
1. Action `download` trong `auth/signed_url.go` + `forward_auth` Caddy verify được.
2. `snapshot/capture.go` live (self-signed read token) + from-recording; handlers.
3. `metadata/exports_repo.go` + startup sweep `processing → failed`.
4. `export/worker.go`: claim → re-validate segment → concat → ffprobe verify → lưu → WS.
5. Validate khoảng export (≤ 2h, `startTime < endTime`, có recording, chưa bị soft-delete).
6. Integration test.

## Success Criteria
- [ ] `POST /media/snapshot` không `atTimestamp` → JPEG từ live, `source='live'`, ≤ 3s.
- [ ] Có `atTimestamp` → JPEG đúng khung hình, `source='playback'`. Không có recording → 404.
- [ ] `watermark: true` → watermark hiện trên ảnh.
- [ ] Snapshot **không** tạo kết nối RTSP thứ hai (verify log MediaMTX).
- [ ] Snapshot hoạt động với `authHTTPExclude` **chỉ giới hạn publish** (không nới cho rtsp read).
- [ ] `POST /media/export` trả 202 < 200ms.
- [ ] `GET /media/export/{id}`: `queued → processing → completed`, `url` tải được qua `media-files`.
- [ ] **`GET` thẳng URL `media-files` không token → 403.** Autoindex tắt.
- [ ] **`media-files` không phục vụ được đường dẫn nào dưới `recordings/`** (trừ khi P4 nhánh B).
- [ ] Export 30 phút → MP4 phát được, độ dài đúng ±2s, đã qua ffprobe verify.
- [ ] Export khoảng không có recording → `failed` + error rõ ràng.
- [ ] **Retention xóa segment giữa export** → job `failed` với error `retention_deleted`,
      không phải lỗi ffmpeg mơ hồ, không để lại file output dở.
- [ ] Kill service giữa export → restart → job `failed` (không kẹt `processing`).
- [ ] Export > 2 giờ → 400.
- [ ] Token `download` của export A **không** tải được export B hay snapshot khác.
- [ ] ffmpeg treo → bị kill theo timeout, job `failed`, không rò process.
- [ ] WS phát `snapshot.created`, `export.completed`.

## Risk Assessment
- **ffmpeg export ngốn CPU làm rớt frame recording** → 1 worker, `nice`/cpu limit trong compose.
  Đo ở P7: so segment count trước/sau khi chạy export.
- **Snapshot mở kết nối RTSP mới tới camera** → vi phạm "1 camera 1 kết nối". Là success
  criterion, không phải khuyến nghị.
- **Concat segment khác codec** → `-c copy` sinh file hỏng câm lặng. ffprobe verify bắt buộc.
- **`media-files` bị cấu hình sai thành root `STORAGE_ROOT`** → lộ toàn bộ kho recording. Hai
  criterion riêng kiểm điều này.
