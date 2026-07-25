---
phase: 3
title: "Recording"
status: pending
priority: P1
dependencies: [1]
---

# Phase 3: Recording

## Overview
Recording continuous + event qua MediaMTX, segment rolling, sinh metadata **chính xác và sửa
được** vào `recordings`, tính `expires_at` theo policy với timezone xác định.

## Requirements

### Functional
- `PUT /media/recording-policies/{cameraId}`: lưu `mode`, `retentionDays`/`customRetentionDays`,
  `storageType`. Áp vào MediaMTX path.
- Continuous recording, segment rolling **10 phút**.
- Mỗi segment đóng → 1 row `recordings` đầy đủ metadata + `expires_at`.
- **`POST /media/recordings/event`** (**mở rộng #2**) — kênh để Control Plane báo sự kiện.
  Không có endpoint này, event recording có code nhưng không ai gọi được.
  Body: `{cameraId, atTimestamp, preRollSec, postRollSec, retentionDays?}`.
- Cắt clip event từ segment continuous. **Không** mở kết nối RTSP thứ hai.
- `GET /media/recordings?cameraId&from&to&merge=true` (**mở rộng #3**) — `merge=true` gộp các
  segment liền kề thành khoảng liên tục cho timeline P4.
- `DELETE /media/recordings/{id}`.
- WS: `recording.started`, `recording.finished`.
- `mode` ∈ {`motion`,`schedule`} → lưu được, kích hoạt trả **501**.
- `storageType` ∈ {`nas`,`minio`,`s3`} → **nhận và lưu policy, nhưng ghi local disk**
  (quyết định Validation Session 1). Bắt buộc tách *ý định* khỏi *thực tế*:
  <!-- Updated: Validation Session 1 - storageType accept-and-warn thay vì 501 -->

  | Cột | Ghi gì | Ý nghĩa |
  |---|---|---|
  | `recording_policies.storage_type` | giá trị Control Plane gửi (vd `s3`) | **Ý định** — giữ nguyên để không mất thông tin cấu hình |
  | `recordings.storage_type` | luôn `'local'` | **Thực tế** — dữ liệu thật sự nằm đâu |

  Kèm metric `storage_type_mismatch{camera_id,requested}` và log cảnh báo mỗi lần set policy lệch.
  Không tách bạch thì `GET /media/recordings` sẽ báo `storageType: s3` cho file nằm trên một ổ
  đĩa POC không backup, không replication — đúng kiểu nhầm lẫn dẫn tới mất dữ liệu.

### `start_time` — nguồn và timezone (bắt buộc)
Plan cũ dùng `expires_at = start_time + retentionDays` mà **không nói `start_time` từ đâu**.
ffprobe cho `duration`/`codec`/`fps`, `os.Stat` cho `file_size` — không cái nào cho `start_time`.
Lệch 7h (Asia/Bangkok vs UTC) → retention xóa sớm 7 tiếng, **mất dữ liệu không hồi phục**, và
test P6 không bắt được vì seed data dùng cùng giả định sai.

- `recordPath` dùng strftime tường minh: `%Y-%m-%d_%H-%M-%S`.
- `TZ=UTC` ở container MediaMTX, service Go, và Postgres (chốt ở P0).
- Parse tên file với `time.ParseInLocation(layout, name, time.UTC)`.
- **Cross-check**: `|start_time − (mtime − duration)|` phải ≤ 60s. Lệch hơn → từ chối ingest,
  ghi lỗi, tăng `recording_ingest_rejected_total`. Không im lặng nhận số sai.

### Non-functional
- Metadata **khớp file thật**, và **sửa được** khi quan sát đầu tiên sai.
- Service restart → reconcile bù metadata, **không** ingest nhầm segment đang ghi.

## Architecture

### Migration `0004_recording_policies_and_metadata_state.sql`
```sql
CREATE TABLE recording_policies (
    camera_id             UUID PRIMARY KEY REFERENCES cameras(id) ON DELETE CASCADE,
    mode                  TEXT NOT NULL CHECK (mode IN ('continuous','event','motion','schedule')),
    retention_days        INT,
    custom_retention_days INT,
    storage_type          TEXT NOT NULL DEFAULT 'local'
                          CHECK (storage_type IN ('local','nas','minio','s3')),
    updated_at            TIMESTAMPTZ NOT NULL DEFAULT now(),
    CHECK (retention_days IS NOT NULL OR custom_retention_days IS NOT NULL)
);

ALTER TABLE recordings
    ADD CONSTRAINT recordings_file_path_key UNIQUE (file_path),
    ADD COLUMN metadata_state TEXT NOT NULL DEFAULT 'provisional'
        CHECK (metadata_state IN ('provisional','confirmed'));
```

### Metadata phải sửa được — `provisional` → `confirmed`
`ON CONFLICT DO NOTHING` biến quan sát đầu tiên thành sự thật vĩnh viễn. Kịch bản thật:
camera treo (RTSP đứng nhưng TCP còn), nhánh B ffprobe file đang mở → `duration=40s` cho segment
sẽ là 10 phút. Lần ingest thật bị `DO NOTHING` nuốt. Reconcile chỉ "file có mà không row → ingest"
nên không sửa. Row sai vĩnh viễn: timeline lệch, export tính offset sai, retention giải phóng
sai dung lượng.

```sql
INSERT INTO recordings (...) VALUES (...)
ON CONFLICT (file_path) DO UPDATE SET
    end_time=EXCLUDED.end_time, duration=EXCLUDED.duration, file_size=EXCLUDED.file_size,
    codec=EXCLUDED.codec, resolution=EXCLUDED.resolution, fps=EXCLUDED.fps,
    expires_at=EXCLUDED.expires_at, metadata_state=EXCLUDED.metadata_state
WHERE recordings.metadata_state = 'provisional';
```
Row `confirmed` không bị ghi đè. Row `provisional` được cập nhật khi có quan sát tốt hơn.

`confirmed` khi: hook branch A báo segment đóng, HOẶC file có mtime cũ hơn 2× debounce và
`file_size` khớp `os.Stat` giữa hai lần đọc cách nhau 5s.

### Phát hiện segment đóng — hai nhánh (theo spike S3), reconcile **ở cả hai**
- **Nhánh A (hook có):** `runOnRecordSegmentComplete` → `POST :8081/internal/recordings/segment-complete`.
- **Nhánh B (hook không):** `fsnotify` + debounce 15s.

Hook MediaMTX là best-effort, không retry, không queue. media-api restart lúc 08:59:50 → segment
roll 09:00:00 mất hook. Nên **reconcile chạy ở cả hai nhánh**, khởi động + mỗi 5 phút.

**Reconcile phải loại trừ segment đang ghi**: bỏ qua file mới nhất mỗi camera path, và bỏ qua
file có mtime trong 30s gần đây. Không có luật này, reconcile-on-startup sẽ ingest chính segment
đang được viết và tạo ra row sai của mục trên.

### `POST :8081/internal/recordings/segment-complete` — không nhận path tùy ý
Endpoint cũ nhận đường dẫn từ body. Kết hợp với P6 (`storage.Delete(file_path)`), nó thành
**arbitrary file delete**: post một path bất kỳ → row được tạo → 15 phút sau retention xóa file
đó → và vì "không tồn tại = nil" nên ghi nhận **thành công**, không alert.

- Yêu cầu `X-Internal-Secret`.
- Nhận `{pathName, segmentName}` — **không** phải path đầy đủ. media-api tự dựng path từ
  `STORAGE_CONTAINER_ROOT` + `pathName` + `segmentName`, mỗi thành phần validate charset.
- Chạy `storage.ToHost()` + `filepath.EvalSymlinks` + kiểm prefix trước mọi thao tác file.
- Truyền path cho ffprobe sau `--` để chặn argument injection (path bắt đầu bằng `-`).

### `expires_at` — tính lúc insert, recompute khi đổi policy
`expires_at = start_time + retentionDays`, tính lúc insert. Nhưng `PUT /recording-policies` có
thể đổi `retentionDays` bất cứ lúc nào; nếu không recompute, siết 30→7 ngày sẽ không có tác dụng
với ~26k row đã có, còn UI Control Plane vẫn hiển thị 7 ngày.

- Khi policy đổi: `UPDATE recordings SET expires_at = start_time + $newRetention
  WHERE camera_id=$1 AND deleted_at IS NULL` trong **cùng transaction**. 26k row là không đáng kể.
- Row có `expires_at IS NULL` (ingest trước khi có policy): P6 gán từ policy hiện tại.

### `storage.Backend` — 3 method, không phải 5
MVP: MediaMTX ghi byte thẳng xuống disk (không qua `Put`); ffprobe/ffmpeg đọc theo path
(không qua `Open`); ký URL là việc của `auth/signed_url.go` (không phải `SignedURL` thứ hai).
`Open() io.ReadSeekCloser` còn là cái bẫy — nó chính là chữ ký để stream byte **qua** media-api,
điều mà ranh giới cấm.

```go
type Backend interface {
    Path(key string) string                                   // key → host path
    Stat(ctx context.Context, key string) (FileInfo, error)
    Delete(ctx context.Context, key string) error             // idempotent: không tồn tại = nil
}
```
`Put`/`Open` thêm khi backend đầu tiên không phải local disk xuất hiện.

### `internal/ffmpeg` — tạo ở phase này, không phải P5
P3 bước cắt clip event đã cần ffmpeg. Wrapper phải có **`exec.CommandContext` với timeout bắt
buộc** ngay từ đầu — không hoãn tới P7, nếu không P3/P5 spawn subprocess không giới hạn suốt
nhiều tuần.

## Related Code Files
- Create: `migrations/0004_recording_policies_and_metadata_state.sql`
- Create: `storage/backend.go`, `storage/localdisk/localdisk.go`
- Create: `internal/ffprobe/ffprobe.go`, `internal/ffmpeg/ffmpeg.go` (timeout bắt buộc)
- Create: `recording/ingest.go`, `recording/policy.go`, `recording/watcher.go`,
  `recording/reconcile.go`, `recording/event_clip.go`, `recording/segment_name.go`
- Create: `metadata/recordings_repo.go`, `metadata/recording_policies_repo.go`
- Create: `api/recordings_handler.go`, `api/recording_policies_handler.go`,
  `api/recordings_event_handler.go`, `api/internal_recording_hook_handler.go`
- Modify: `gateway/mediamtx.go`, `websocket/events.go`
- Create: `tests/recording_integration_test.go`

## Implementation Steps
1. Migration 0004 (recording_policies + unique file_path + metadata_state).
2. `storage/backend.go` (3 method) + `localdisk` + test: Delete idempotent, traversal bị chặn.
3. `internal/ffmpeg` + `internal/ffprobe`, timeout bắt buộc, `--` trước path.
4. `recording/segment_name.go` — parse strftime → `start_time` UTC + cross-check mtime.
5. `PUT /media/recording-policies/{cameraId}` → lưu → patch MediaMTX → **recompute `expires_at`**.
6. `recording.IngestSegment(pathName, segmentName)` — resolve path an toàn → ffprobe →
   `expires_at` → upsert `DO UPDATE ... WHERE provisional`.
7. Trigger theo nhánh A/B (từ spike S3) + reconcile ở **cả hai**, loại trừ segment đang ghi.
8. `POST /media/recordings/event` + `event_clip.go` (`-ss/-to -c copy`).
9. `GET /media/recordings` (có `merge=true`), `DELETE /media/recordings/{id}`.
10. Metric `media_disk_free_bytes` + capacity calc (6 cam × bitrate × retention) ghi vào report.
11. Integration test.

## Success Criteria
- [ ] Set policy continuous/7d → MediaMTX ghi, file xuất hiện.
- [ ] 2 segment đóng → 2 row, `duration`/`file_size`/`codec` khớp ffprobe file thật.
- [ ] **Wall-clock test**: ghi segment lúc T (giờ thật đã biết) → `start_time` = T dạng UTC,
      lệch ≤ 1s. Chạy lại với `TZ=Asia/Bangkok` trên host → vẫn đúng hoặc bị từ chối, **không**
      âm thầm lệch 7h.
- [ ] `expires_at = start_time + 7d` chính xác.
- [ ] **Sửa được metadata**: đóng băng nguồn RTSP giữa segment → row `provisional` sai →
      sau khi file hoàn tất, row được **cập nhật** khớp ffprobe cuối, `metadata_state='confirmed'`.
- [ ] Ingest lại segment đã `confirmed` → không đổi (idempotent).
- [ ] **Reconcile-on-startup không ingest segment đang ghi**: restart lúc đang ghi → segment
      active không sinh row cho tới khi đóng.
- [ ] Kill service giữa chừng → restart → reconcile bù đủ segment bị bỏ sót.
- [ ] Đổi policy 30d→7d → `expires_at` của row cũ được recompute.
- [ ] `POST /media/recordings/event` → clip đúng khoảng, `recording_type='event'`,
      **không** kết nối RTSP thứ hai (verify log MediaMTX).
- [ ] `/internal/recordings/segment-complete` thiếu secret → 401.
- [ ] Post `segmentName` chứa `../` hoặc bắt đầu bằng `-` → 400, không chạy ffprobe.
- [ ] `storageType: s3` → 200, `recording_policies.storage_type='s3'` (ý định giữ nguyên),
      nhưng `recordings.storage_type='local'` (thực tế đúng), metric `storage_type_mismatch` tăng,
      có log cảnh báo. **Không** có row nào báo `s3` cho file nằm trên local disk.
- [ ] `mode: motion` → lưu được policy, kích hoạt trả **501**.
- [ ] `merge=true` gộp đúng segment liền kề, tách đúng chỗ có lỗ hổng.
- [ ] 6 camera ghi đồng thời 30 phút, không mất segment.
- [ ] ffmpeg treo → bị kill theo timeout, không rò process.

## Risk Assessment
- **Disk đầy** → MediaMTX ngừng ghi câm lặng. Metric + capacity calc từ phase này; emergency
  mode và alerting ở P6/P7.
- **Nhánh B đọc nhầm segment đang ghi** → đã có `provisional`/`confirmed` + reconcile sửa.
- **Codec đổi giữa các segment** (camera đổi profile) → phá concat ở P4 nhánh B và export P5.
  Ghi nhận codec mỗi segment; cảnh báo khi đổi.
- **26k row/30 ngày** — không đáng lo, index có sẵn.
- **`ON DELETE CASCADE` trên `recording_policies` nhưng `recordings.camera_id` không cascade**
  → xóa camera bị chặn bởi FK từ row đã soft-delete. Chấp nhận trong MVP: **không có luồng
  decommission camera**. Ghi nhận là nợ kỹ thuật, không giả vờ reconciler xử lý được.
