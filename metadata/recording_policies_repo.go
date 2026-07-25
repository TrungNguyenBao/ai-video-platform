package metadata

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// RecordingPolicy là chính sách recording đã lưu của một camera.
//
// storage_type ở đây là Ý ĐỊNH của Control Plane. Nơi dữ liệu THỰC SỰ nằm ghi ở
// recordings.storage_type và trong MVP luôn là 'local'. Trộn hai cột này lại sẽ
// khiến GET /media/recordings báo 's3' cho file nằm trên một ổ đĩa POC không
// backup — đúng kiểu nhầm lẫn dẫn tới mất dữ liệu.
type RecordingPolicy struct {
	CameraExtID         string
	Mode                string
	RetentionDays       *int
	CustomRetentionDays *int
	StorageType         string
	UpdatedAt           time.Time
}

// RecordingPoliciesRepo đọc/ghi bảng recording_policies.
type RecordingPoliciesRepo struct{ db *DB }

// NewRecordingPoliciesRepo tạo repository.
func NewRecordingPoliciesRepo(db *DB) *RecordingPoliciesRepo {
	return &RecordingPoliciesRepo{db: db}
}

// Upsert lưu policy VÀ tính lại expires_at của recording đã có trong cùng một
// transaction. Trả về policy sau khi ghi và số row đã được tính lại.
//
// Cùng transaction là bắt buộc. Siết retention 30 ngày xuống 7 mà không tính lại
// thì hàng chục nghìn row cũ giữ nguyên hạn 30 ngày trong khi UI Control Plane
// hiển thị 7 — retention "đã siết" nhưng disk không hề được giải phóng, và không
// ai phát hiện cho tới lúc đầy đĩa. Tách thành hai lệnh riêng thì một lỗi giữa
// chừng để lại đúng trạng thái đó một cách vĩnh viễn.
//
// effectiveRetentionDays do tầng recording quyết định (custom thắng retentionDays);
// repo chỉ nhận con số cuối cùng để không có hai nơi cùng diễn giải chính sách.
func (r *RecordingPoliciesRepo) Upsert(
	ctx context.Context, cameraExtID string, p RecordingPolicy, effectiveRetentionDays int,
) (saved RecordingPolicy, recomputed int64, err error) {
	tx, err := r.db.Pool.Begin(ctx)
	if err != nil {
		return RecordingPolicy{}, 0, fmt.Errorf("mở transaction: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op sau Commit

	var cameraID string
	err = tx.QueryRow(ctx, `SELECT id FROM cameras WHERE ext_id = $1`, cameraExtID).Scan(&cameraID)
	if errors.Is(err, pgx.ErrNoRows) {
		return RecordingPolicy{}, 0, ErrNotFound
	}
	if err != nil {
		return RecordingPolicy{}, 0, fmt.Errorf("đọc camera %q: %w", cameraExtID, err)
	}

	const upsert = `
INSERT INTO recording_policies (camera_id, mode, retention_days, custom_retention_days, storage_type, updated_at)
VALUES ($1, $2, $3, $4, $5, now())
ON CONFLICT (camera_id) DO UPDATE
   SET mode = EXCLUDED.mode,
       retention_days = EXCLUDED.retention_days,
       custom_retention_days = EXCLUDED.custom_retention_days,
       storage_type = EXCLUDED.storage_type,
       updated_at = now()
RETURNING mode, retention_days, custom_retention_days, storage_type, updated_at`
	saved.CameraExtID = cameraExtID
	err = tx.QueryRow(ctx, upsert,
		cameraID, p.Mode, p.RetentionDays, p.CustomRetentionDays, p.StorageType,
	).Scan(&saved.Mode, &saved.RetentionDays, &saved.CustomRetentionDays,
		&saved.StorageType, &saved.UpdatedAt)
	if err != nil {
		return RecordingPolicy{}, 0, fmt.Errorf("lưu policy camera %q: %w", cameraExtID, err)
	}

	// Tính lại từ start_time chứ không phải từ expires_at cũ: cộng dồn hiệu số
	// sẽ tích luỹ sai sau vài lần đổi policy, còn start_time là dữ kiện bất biến.
	const recompute = `
UPDATE recordings
   SET expires_at = start_time + make_interval(days => $2::int)
 WHERE camera_id = $1`
	tag, err := tx.Exec(ctx, recompute, cameraID, effectiveRetentionDays)
	if err != nil {
		return RecordingPolicy{}, 0, fmt.Errorf("tính lại expires_at camera %q: %w", cameraExtID, err)
	}

	if err := tx.Commit(ctx); err != nil {
		return RecordingPolicy{}, 0, fmt.Errorf("commit policy camera %q: %w", cameraExtID, err)
	}
	return saved, tag.RowsAffected(), nil
}

// Get đọc policy của một camera. ErrNotFound khi camera chưa có policy.
func (r *RecordingPoliciesRepo) Get(ctx context.Context, cameraExtID string) (RecordingPolicy, error) {
	const q = `
SELECT p.mode, p.retention_days, p.custom_retention_days, p.storage_type, p.updated_at
  FROM recording_policies p
  JOIN cameras c ON c.id = p.camera_id
 WHERE c.ext_id = $1`
	p := RecordingPolicy{CameraExtID: cameraExtID}
	err := r.db.Pool.QueryRow(ctx, q, cameraExtID).Scan(
		&p.Mode, &p.RetentionDays, &p.CustomRetentionDays, &p.StorageType, &p.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return RecordingPolicy{}, ErrNotFound
	}
	if err != nil {
		return RecordingPolicy{}, fmt.Errorf("đọc policy camera %q: %w", cameraExtID, err)
	}
	return p, nil
}

// ModesByCameraExtID trả về mode đang đặt của từng camera, khoá theo ext_id.
//
// Reconciler dùng nó để hội tụ cờ `record` của MediaMTX. Camera chưa có policy
// không xuất hiện trong map — người gọi hiểu là "không ghi".
func (r *RecordingPoliciesRepo) ModesByCameraExtID(ctx context.Context) (map[string]string, error) {
	const q = `
SELECT c.ext_id, p.mode
  FROM recording_policies p
  JOIN cameras c ON c.id = p.camera_id`
	rows, err := r.db.Pool.Query(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("đọc recording_policies: %w", err)
	}
	defer rows.Close()

	out := make(map[string]string)
	for rows.Next() {
		var extID, mode string
		if err := rows.Scan(&extID, &mode); err != nil {
			return nil, err
		}
		out[extID] = mode
	}
	return out, rows.Err()
}
