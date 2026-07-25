---
phase: 6
title: "Retention"
status: pending
priority: P1
dependencies: [3]
---

# Phase 6: Retention

## Overview
Job dọn dẹp theo `expires_at`: **idempotent**, ghi trạng thái/lỗi xóa để Control Plane hiển thị,
và **không xóa file đang được đọc**.

`CLAUDE.md:46` yêu cầu đúng hai điều: job idempotent, và ghi trạng thái/lỗi xóa. Phase này làm
đúng hai điều đó — không thêm bảng lịch sử chạy, không thêm endpoint status, không backoff mũ.

## Requirements

### Functional
- Job định kỳ (mặc định 15 phút) xóa recording có `expires_at < now()`.
- **Thứ tự: xóa file trước, đánh dấu row sau.** Ngược lại để lại file mồ côi không ai biết xóa.
- File đã không tồn tại → thành công (idempotent), không phải lỗi.
- Xóa thất bại → ghi `delete_error`, tăng `delete_attempts`, **giữ row** để retry và để
  Control Plane thấy qua `GET /media/recordings?deleteStatus=failed`.
- **Grace period**: không xóa row có `expires_at` vừa qua trong vòng
  `max(PLAYBACK_URL_TTL, EXPORT_MAX_DURATION)` (mặc định 2 giờ). Chống race với reader.
- Gán `expires_at` cho row NULL từ policy hiện tại (thay vì chỉ đếm chúng).
- Dọn snapshot/export theo `expires_at` (cột do P5 thêm ở migration 0005).
- Batch giới hạn 500 row/lần.

### Không làm (đã cắt — YAGNI cho POC 6 camera)
| Cắt | Lý do |
|---|---|
| `retention_runs` (bảng lịch sử) | `CLAUDE.md:46` yêu cầu trạng thái **per-row**, `delete_error` đã đủ. Lịch sử chạy phục vụ một UI không ai đặt hàng |
| `GET /retention/status` | Cùng lý do. Trạng thái đọc qua `/media/recordings?deleteStatus=failed` + metric |
| Backoff mũ + `next_retry_at` | Job chạy 15 phút/lần trên local disk cùng host. 15 phút **đã là** backoff. Retry mỗi chu kỳ |
| `pg_try_advisory_lock` | Deploy là một service compose duy nhất. Và lock session-scoped trên pool pgx rò rỉ: panic giữa batch hoặc unlock trúng connection khác → lock kẹt vĩnh viễn → **retention chết câm lặng nhiều tuần**, không log, không metric. Máy móc này tạo ra chính lỗi nó định ngăn |

Nếu sau này thực sự chạy nhiều instance: dùng `pg_advisory_xact_lock` trong transaction tường
minh, không phải `pg_try_advisory_lock` trên connection pool.

## Architecture

### Migration `0006_retention_tracking.sql`
```sql
ALTER TABLE recordings
    ADD COLUMN deleted_at      TIMESTAMPTZ,
    ADD COLUMN delete_error    TEXT,
    ADD COLUMN delete_attempts INT NOT NULL DEFAULT 0;

CREATE INDEX idx_rec_pending_delete ON recordings (expires_at)
    WHERE deleted_at IS NULL;
```
`exports.expires_at` / `snapshots.expires_at` do **P5** tạo (`0005_export_snapshot_expiry.sql`).
Phase này chỉ tiêu thụ chúng. Nếu P6 chạy trước P5, bước dọn export/snapshot bị hoãn tới khi
0005 được apply — không chặn phần recording.

**Soft delete.** Row giữ lại với `deleted_at` để Control Plane thấy lịch sử và để job không xóa lại.

### `deleted_at IS NULL` là mặc định tầng repository
Đây là điều kiện dễ quên nhất. Nếu chỉ `GET /recordings` lọc, thì timeline P4, cấp session
playback P4, validate khoảng export P5, và snapshot-from-recording P5 đều đọc row tombstone —
trả về khoảng thời gian mà byte đã biến mất.

`metadata/recordings_repo.go` áp `deleted_at IS NULL` mặc định ở **mọi** query đọc. Muốn đọc cả
row đã xóa phải gọi biến thể `...IncludingDeleted()` tường minh.

### Vòng chạy
```
tạo context có timeout
SELECT ... WHERE expires_at < now() - GRACE_PERIOD
            AND deleted_at IS NULL
       ORDER BY expires_at LIMIT 500
mỗi row:
   storage.Delete(ToHost(file_path))
     thành công → deleted_at=now(), delete_error=NULL
     thất bại   → delete_attempts+1, delete_error=<msg>   (row giữ nguyên)
cập nhật metric: retention_deleted_total, retention_failed_total,
                 retention_pending, retention_last_run_timestamp_seconds
```

`retention_last_run_timestamp_seconds` thay cho bảng `retention_runs`: alert khi nó cũ hơn
3× chu kỳ là đủ phát hiện "job chết", rẻ hơn một bảng + một endpoint.

`storage.Delete` idempotent từ P3 (không tồn tại = nil) — tiền đề của phase này.

### Chế độ khẩn cấp khi hết disk
Retention thuần theo thời gian không thu hồi sớm được. Dưới ngưỡng cứng (`DISK_FLOOR_BYTES`):
- Xóa oldest-first bất kể `expires_at`, có giới hạn số lượng, **ghi log rõ ràng** và tăng
  `retention_emergency_deleted_total`.
- Từ chối job export mới với **507**.
Không có cái này, disk đầy → MediaMTX ngừng ghi câm lặng, không cơ chế nào phục hồi.

### Dry-run
`RETENTION_DRY_RUN=true` cho lần deploy đầu: log "sẽ xóa N row / M bytes" mà không xóa.
Metric `retention_dry_run` = 1 để trạng thái này **nhìn thấy được** — mặc định dry-run mà không
ai biết thì disk vẫn đầy trong khi mọi người tưởng retention đang chạy.

## Related Code Files
- Create: `migrations/0006_retention_tracking.sql`
- Create: `recording/retention.go`, `recording/emergency.go`
- Modify: `metadata/recordings_repo.go` (mặc định `deleted_at IS NULL`, `MarkDeleted`,
  `MarkDeleteFailed`, filter `deleteStatus`)
- Modify: `metadata/snapshots_repo.go`, `metadata/exports_repo.go` (dọn theo `expires_at`)
- Modify: `api/recordings_handler.go` (query param `deleteStatus`)
- Modify: `storage/localdisk/localdisk.go` (Delete idempotent, xóa thư mục rỗng)
- Modify: `metrics/` (5 metric retention)
- Create: `tests/retention_integration_test.go`

## Implementation Steps
1. Migration 0006.
2. `metadata/recordings_repo.go`: `deleted_at IS NULL` mặc định + `...IncludingDeleted()`;
   `MarkDeleted`, `MarkDeleteFailed`; filter `deleteStatus=failed`.
3. `recording/retention.go`: batch + grace period + gán `expires_at` cho row NULL.
4. Dọn snapshot/export theo `expires_at`.
5. `recording/emergency.go` — ngưỡng disk, oldest-first, 507 cho export mới.
6. Metrics + dry-run visibility.
7. Integration test đủ kịch bản dưới.

## Success Criteria
- [ ] Row `expires_at` quá hạn (ngoài grace) → file bị xóa + `deleted_at` được set.
- [ ] Row chưa quá hạn → **không** bị đụng.
- [ ] **Grace period**: row vừa hết hạn 5 phút trước → **chưa** bị xóa.
- [ ] Chạy job 2 lần liên tiếp → lần 2 không làm gì, không lỗi.
- [ ] File đã bị xóa thủ công trước → job đánh dấu thành công, không báo lỗi.
- [ ] Storage lỗi (chmod read-only) → `delete_error` có nội dung, `delete_attempts=1`,
      **row còn nguyên**. Sửa lỗi → chu kỳ sau xóa được, `delete_error` về NULL.
- [ ] `GET /media/recordings` **không** trả row đã `deleted_at`.
- [ ] **Timeline (`merge=true`), cấp session playback, validate export, snapshot-from-recording
      đều không thấy row đã soft-delete.** Test riêng từng cái — đây là lỗi dễ sót nhất.
- [ ] Row `expires_at IS NULL` → được gán từ policy hiện tại, không tồn tại vĩnh viễn.
- [ ] Retention 7 ngày: seed `start_time` 8 ngày trước → bị xóa. 6 ngày trước → giữ.
- [ ] Export/snapshot quá `expires_at` → bị dọn.
- [ ] **Emergency**: giả lập disk dưới `DISK_FLOOR_BYTES` → xóa oldest-first có log,
      `POST /media/export` trả 507.
- [ ] `RETENTION_DRY_RUN=true` → log "sẽ xóa N row/M bytes", **không** xóa, `retention_dry_run`=1.
- [ ] Metric `retention_last_run_timestamp_seconds` cập nhật mỗi chu kỳ.
- [ ] Job chạy trong lúc đang recording → không gián đoạn ghi.

## Risk Assessment
- **Xóa nhầm dữ liệu chưa hết hạn** — không hồi phục được. Bảo vệ: query chỉ dựa `expires_at`
  + grace; test "chưa hết hạn thì không đụng"; dry-run mặc định lần deploy đầu, chỉ tắt sau khi
  xem log một chu kỳ.
- **Lỗi timezone ở P3 khiến `expires_at` lệch 7h** → retention xóa sớm 7 tiếng và test ở đây
  **không bắt được** vì seed data dùng cùng giả định sai. Phòng thủ nằm ở P3 (wall-clock test),
  không nằm ở đây. Ghi nhận sự phụ thuộc này.
- **File mồ côi** (file còn, row mất) → reconcile scan định kỳ đối chiếu thư mục với DB, báo qua
  `orphan_files_total`. **Không tự xóa file lạ** — chỉ báo.
- **Emergency mode xóa nhầm dữ liệu quan trọng** → có giới hạn số lượng, log đầy đủ, metric riêng.
  Là lựa chọn giữa mất dữ liệu cũ nhất và ngừng ghi hoàn toàn — chọn cái đầu, nhưng phải nhìn thấy.
