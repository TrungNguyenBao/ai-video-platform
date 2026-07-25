package metadata

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// Trạng thái metadata của một recording.
const (
	MetadataProvisional = "provisional"
	MetadataConfirmed   = "confirmed"
)

// Recording là một segment đã ghi cùng metadata trích từ file thật.
type Recording struct {
	ID            string
	CameraExtID   string
	FilePath      string // key trong không gian tên container
	StartTime     time.Time
	EndTime       time.Time
	DurationSec   int
	FileSize      int64
	Codec         string
	Resolution    string
	FPS           int
	RecordingType string
	StorageType   string
	ExpiresAt     *time.Time
	MetadataState string
}

// UpsertOutcome cho biết lần ingest này đã làm gì với DB.
type UpsertOutcome string

const (
	OutcomeInserted UpsertOutcome = "inserted"
	OutcomeUpdated  UpsertOutcome = "updated"
	// OutcomeUnchanged: row đã `confirmed` nên không bị ghi đè. Ingest lại một
	// segment đã chốt là chuyện bình thường (hook + reconcile cùng thấy nó), nên
	// đây KHÔNG phải lỗi.
	OutcomeUnchanged UpsertOutcome = "unchanged"
)

// RecordingsRepo đọc/ghi bảng recordings.
type RecordingsRepo struct{ db *DB }

// NewRecordingsRepo tạo repository.
func NewRecordingsRepo(db *DB) *RecordingsRepo { return &RecordingsRepo{db: db} }

// Upsert ghi metadata segment, cho phép SỬA quan sát trước đó nếu nó còn
// `provisional`.
//
// `ON CONFLICT DO NOTHING` biến quan sát đầu tiên thành sự thật vĩnh viễn:
// camera treo giữa segment → ffprobe đọc file đang mở → duration 40s cho segment
// sẽ là 10 phút → lần ingest thật bị nuốt → timeline lệch, export tính offset
// sai, retention giải phóng sai dung lượng. `DO UPDATE ... WHERE provisional`
// giữ được tính idempotent mà vẫn sửa được số liệu sai.
//
// Row đã `confirmed` không bao giờ bị ghi đè: nó được đo trên file đã đóng, còn
// mọi quan sát sau đó không thể tốt hơn.
func (r *RecordingsRepo) Upsert(ctx context.Context, rec Recording) (string, UpsertOutcome, error) {
	var cameraID string
	err := r.db.Pool.QueryRow(ctx,
		`SELECT id FROM cameras WHERE ext_id = $1`, rec.CameraExtID).Scan(&cameraID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", ErrNotFound
	}
	if err != nil {
		return "", "", fmt.Errorf("đọc camera %q: %w", rec.CameraExtID, err)
	}

	const q = `
INSERT INTO recordings (camera_id, file_path, start_time, end_time, duration, file_size,
                        codec, resolution, fps, recording_type, storage_type, expires_at,
                        metadata_state)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)
ON CONFLICT (file_path) DO UPDATE SET
    end_time       = EXCLUDED.end_time,
    duration       = EXCLUDED.duration,
    file_size      = EXCLUDED.file_size,
    codec          = EXCLUDED.codec,
    resolution     = EXCLUDED.resolution,
    fps            = EXCLUDED.fps,
    expires_at     = EXCLUDED.expires_at,
    metadata_state = EXCLUDED.metadata_state
  WHERE recordings.metadata_state = 'provisional'
RETURNING id, (xmax = 0) AS inserted`
	var id string
	var inserted bool
	err = r.db.Pool.QueryRow(ctx, q,
		cameraID, rec.FilePath, rec.StartTime, nullTime(rec.EndTime), nullInt(rec.DurationSec),
		nullInt64(rec.FileSize), nullStr(rec.Codec), nullStr(rec.Resolution), nullInt(rec.FPS),
		rec.RecordingType, rec.StorageType, rec.ExpiresAt, rec.MetadataState,
	).Scan(&id, &inserted)

	// Không có row trả về = mệnh đề WHERE của DO UPDATE loại nó ra, tức row đã
	// `confirmed`. Đây là đường đi thường gặp, không phải lỗi.
	if errors.Is(err, pgx.ErrNoRows) {
		return "", OutcomeUnchanged, nil
	}
	if err != nil {
		return "", "", fmt.Errorf("ghi recording %q: %w", rec.FilePath, err)
	}
	if inserted {
		return id, OutcomeInserted, nil
	}
	return id, OutcomeUpdated, nil
}

// nullTime/nullInt/nullInt64/nullStr đổi zero value thành NULL.
//
// Cần thiết vì ffprobe có thể không đọc được một trường: ghi 0 hay "" sẽ thành
// một con số SAI mà không cách nào phân biệt với số đo thật, còn NULL nói đúng
// điều đang xảy ra — chưa biết.
func nullTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	u := t.UTC()
	return &u
}

func nullInt(v int) *int {
	if v == 0 {
		return nil
	}
	return &v
}

func nullInt64(v int64) *int64 {
	if v == 0 {
		return nil
	}
	return &v
}

func nullStr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
