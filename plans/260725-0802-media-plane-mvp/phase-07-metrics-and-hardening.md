---
phase: 7
title: "Metrics & Hardening"
status: pending
priority: P2
dependencies: [2, 4, 6]
---

# Phase 7: Metrics & Hardening

## Overview
Hoàn tất Prometheus metrics, alerting, load test 6 camera đồng thời, và báo cáo nghiệm thu MVP.

## Requirements

### Metrics — 5 nhóm BẮT BUỘC (đúng `CLAUDE.md:51`)
`CLAUDE.md:51` liệt kê: FPS, bitrate, latency, disk usage, session/viewer count. **Năm nhóm.**

| Metric | Kiểu | Nhãn | Nguồn |
|---|---|---|---|
| `media_stream_fps` | Gauge | `camera_id` | MediaMTX `:9998` (tên metric từ spike S7) |
| `media_stream_bitrate_bps` | Gauge | `camera_id` | MediaMTX `:9998` |
| `media_live_latency_seconds` | Histogram | `camera_id`, `protocol` | Sampler định kỳ (khó nhất — làm sớm) |
| `media_disk_usage_bytes` / `media_disk_free_bytes` | Gauge | `mount` | `syscall.Statfs` trên `STORAGE_ROOT` |
| `media_sessions_active` / `media_viewers_total` | Gauge | `protocol`, `camera_id` | `stream_sessions` + MediaMTX paths |

`media_sessions_active` đếm **chỉ** row `stream_sessions` do `/live` và `/playback` cấp. P1 đã
tách liveness camera ra khỏi bảng này — nếu không, gauge sẽ đếm cả state camera và báo thừa vĩnh viễn.
Phải định nghĩa **ai đóng session row**, nếu không gauge chỉ tăng.

### Metrics tùy chọn (đã thêm ở phase trước — KHÔNG thuộc Định nghĩa Done)
`retention_*` (5), `export_queue_depth`, `orphan_files_total`, `reconcile_skipped_total`,
`recording_ingest_rejected_total`. Hữu ích nhưng không gate nghiệm thu — phân biệt rõ để một
metric bắt buộc thiếu (latency histogram) không lẫn vào đám tùy chọn.

### Alerting — bắt buộc, không phải tùy chọn
Không có kênh thông báo thì mọi chữ "cảnh báo" trong plan này là no-op: `media_disk_free_bytes`
chỉ là biểu đồ không ai nhìn. Thêm **Alertmanager** (hoặc webhook tương đương) với tối thiểu:
- `disk_free < 15%` → warning; `< DISK_FLOOR` → critical
- `retention_last_run_timestamp_seconds` cũ hơn 3× chu kỳ → critical (job chết)
- `stream.offline` kéo dài > 10 phút → warning
- `recordings_without_expiry > 0` → warning

### Hardening
- Graceful shutdown: drain HTTP, dừng worker, đóng WS, đánh dấu job đang chạy.
- Structured logging (`log/slog`) + `request_id`.
- Rà soát log **toàn hệ thống**, gồm cả **container MediaMTX và Caddy** — token nằm trong query
  string nên nó sẽ vào access log của chúng, không chỉ của media-api.
- `SIGNING_SECRET` / `INTERNAL_HOOK_SECRET` / khóa JWT chỉ từ env/file.

> Preflight checks, secret validation, rate limiting, và ffmpeg timeout **không** ở phase này —
> đã dời lên P0 (preflight, secret), P2 (rate limit), P3 (ffmpeg timeout). Chúng là tính đúng
> đắn, không phải đánh bóng, và để tới cuối thì P3/P5 đã chạy nhiều tuần với subprocess không
> giới hạn.

### Load test
6 camera × 30 phút: live + recording + 1 export + retention chạy đồng thời.
Đo CPU, RAM, disk I/O, packet loss, frame rớt, và **so segment count trước/sau** để chứng minh
export không làm rớt frame recording.

## Architecture
`metrics/collectors.go` gom hai nguồn. Prometheus scrape **cả hai target** (media-api `:8081`
và MediaMTX `:9998`) — đơn giản hơn re-export, trừ khi cần join nhãn.
`GET /metrics` nằm trên port nội bộ `:8081`, không expose public.

## Related Code Files
- Create: `metrics/registry.go`, `metrics/collectors.go`, `metrics/disk.go`, `metrics/latency.go`
- Create: `api/middleware_requestid.go`
- Modify: `cmd/media-api/main.go` (graceful shutdown)
- Modify: `deploy/docker-compose.yml` (prometheus, alertmanager, resource limits)
- Modify: `deploy/mediamtx.yml`, `deploy/Caddyfile` (tắt/strip token khỏi access log)
- Create: `deploy/prometheus.yml`, `deploy/alerts.yml`, `deploy/alertmanager.yml`
- Create: `tests/load/six-camera-load-test.md`
- Create: `docs/system-architecture.md`, `docs/deployment.md`
- Create: `plans/reports/acceptance-260725-media-plane-mvp-report.md`

## Implementation Steps
1. `metrics/registry.go` + collectors; expose `/metrics` trên `:8081`.
2. `metrics/disk.go` (`Statfs`), `metrics/latency.go` (sampler).
3. Định nghĩa vòng đời session row + ai đóng nó; wire `media_sessions_active`.
4. Graceful shutdown.
5. Prometheus + Alertmanager + `alerts.yml`.
6. Strip/tắt token trong access log MediaMTX và Caddy; rà soát log toàn hệ thống.
7. Load test 6 camera × 30 phút, ghi số liệu.
8. `docs/system-architecture.md`, `docs/deployment.md`. **Bắt buộc có mục "Nợ kỹ thuật có điều
   kiện trước production"** ghi rõ hai thứ (Validation Session 1):
   - JWT tối giản không có scope camera → cần thêm claim `cameras` + middleware 403.
   - Latency <1s và khởi tạo <3s chưa nghiệm thu với camera thật.
   <!-- Updated: Validation Session 1 -->
9. Đo lại latency với camera thật nếu đã có tại thời điểm P7; nếu chưa, ghi "chưa nghiệm thu"
   vào báo cáo nghiệm thu thay vì bỏ trống.
10. Báo cáo nghiệm thu đối chiếu **từng dòng** Định nghĩa Done trong `plan.md`.

## Success Criteria
- [ ] `GET :8081/metrics` trả đủ **5 nhóm bắt buộc**, giá trị đổi đúng thực tế.
- [ ] Prometheus scrape thành công cả media-api và MediaMTX.
- [ ] **Alertmanager nhận và gửi được** ít nhất 1 alert thật (giả lập disk thấp).
- [ ] `media_sessions_active` trở về 0 sau khi mọi session hết hạn (không tăng vĩnh viễn).
- [ ] Load test 6 camera × 30 phút: không mất segment, không rớt kết nối, CPU/RAM ghi rõ.
- [ ] Export đồng thời với recording → segment count không giảm.
- [ ] `SIGTERM` → drain xong mới thoát, job đang chạy được đánh dấu sạch.
- [ ] Rà soát log **media-api + MediaMTX + Caddy**: không có token, JWT, credential RTSP, secret.
- [ ] `git log -p | grep` không có secret nào bị commit.
- [ ] `docs/system-architecture.md` + `docs/deployment.md` phản ánh đúng hệ thống đã build.
- [ ] Báo cáo nghiệm thu đối chiếu **từng dòng** Định nghĩa Done; mục nào không đạt phải ghi rõ
      là **không đạt** kèm lý do — không đánh dấu đạt khi chưa đo.

## Risk Assessment
- **Cám dỗ đánh dấu Done mà không đo** — latency, load test, disk là những mục dễ "coi như đạt".
  Báo cáo nghiệm thu bắt buộc có số liệu thật cho từng mục định lượng.
- **Máy POC không kham nổi 6 camera** → phát hiện ở đây là muộn. P3 đã có capacity calc và đo
  tài nguyên khi recording 6 camera.
- **Tên metric MediaMTX đổi giữa các version** → pin version trong compose; tên lấy từ spike S7.
- **`:8081` bị expose ra ngoài** → `/metrics` lộ thông tin camera, `/internal/auth` thành oracle.
  Firewall + `X-Internal-Secret` (P2). Test truy cập từ host thứ hai ngoài mạng cho phép.
