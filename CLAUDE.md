# CLAUDE.md — ai-video-platform (Media Plane)

> Đặt file này ở gốc repo với tên `CLAUDE.md`. AI đọc nó mỗi lượt.

## Sản phẩm này là gì
Hạ tầng video dùng chung: ingest RTSP, live streaming (WebRTC/HLS), recording,
playback, snapshot, export, media metadata. KHÔNG làm AI, KHÔNG chứa logic nghiệp vụ.

## Ranh giới BẤT DI BẤT DỊCH (vi phạm = sai)
- KHÔNG detection/tracking/counting. KHÔNG dashboard. KHÔNG user management.
- KHÔNG chứa logic nghiệp vụ sự kiện — chỉ phát sự kiện hạ tầng (stream/recording/export).
- KHÔNG lưu video/ảnh trong DB — chỉ metadata + đường dẫn tới storage.
- Chỉ tin JWT do Control Plane ký. Mọi live/playback trả **signed URL có hạn**.
- Browser kết nối media TRỰC TIẾP tới platform này; KHÔNG cho browser chạm Media Gateway.

## Tech stack & cấu trúc
- Go (khuyến nghị) hoặc C++. Media Gateway: **MediaMTX**.
- Cấu trúc: `cmd/`, `api/`, `gateway/`, `stream/`, `live/`, `playback/`, `recording/`,
  `snapshot/`, `export/`, `storage/`, `metadata/`, `websocket/`, `auth/`, `metrics/`,
  `monitoring/`, `config/`, `internal/`, `tests/`.
- Storage adapter: Local Disk, NAS, MinIO, S3-compatible (interface chung, đổi backend
  không sửa business).
- REST theo OpenAPI 3.0; expose Prometheus metrics.

## Contract (nguồn sự thật)
- API: xem `openapi-media.yaml`. DB: `schema-media.sql` (DB RIÊNG, tách Control Plane).
- Control Plane gọi: `GET /media/live/{cameraId}`, `GET /media/playback`,
  `PUT /media/recording-policies/{cameraId}`, quản lý recordings/snapshots/exports.
- WebSocket phát: `stream.online/offline`, `recording.started/finished`,
  `export.completed`, `snapshot.created`.

## Yêu cầu chính (MVP)
- Một camera CHỈ một kết nối tới Gateway; Gateway tự reconnect.
- Live: WebRTC ưu tiên, HLS fallback. Độ trễ < 1s LAN; khởi tạo stream < 3s.
- Recording: continuous + event; rolling; retention 7/15/30 ngày; auto cleanup theo
  `expires_at`.
- Playback: timeline, seek, tốc độ 1x/2x/4x, jump-to-event.
- Snapshot từ live/playback; export MP4 bất đồng bộ có trạng thái job.
- Signed playback/snapshot URL; audit lần cấp phát; không log token.
- MVP quy mô **6 camera** (không phải 100 như bản Media gốc — thu hẹp cho POC).

## Việc hay làm sai — chú ý
- Đừng transcode/serve byte qua API service của Control Plane — byte đi thẳng browser↔media.
- Kiểm tra thật khả năng MediaMTX cho playback 2x/4x & event recording sớm (Sprint 0–1),
  có fallback nếu chưa hỗ trợ.
- Retention job phải idempotent và ghi trạng thái/lỗi xóa để Control Plane hiển thị.

## Định nghĩa Done
- Test: integration cho cấp live/playback session, recording→metadata, retention cleanup.
- Đo được độ trễ live < 1s LAN trong môi trường POC.
- Metrics Prometheus: FPS, bitrate, latency, disk usage, session/viewer count.

## Cách làm việc với AI
- Lát cắt dọc: ingest 1 camera → live 1 camera → recording → playback → snapshot.
- Không chắc thì đọc `openapi-media.yaml` + PRD mục 10, KHÔNG đoán.
