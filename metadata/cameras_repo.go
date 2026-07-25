package metadata

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// ErrNotFound trả về khi không có row khớp.
var ErrNotFound = errors.New("không tìm thấy")

// CameraState là trạng thái sống/chết mới nhất reconciler quan sát được.
type CameraState string

const (
	CameraUnknown CameraState = "unknown"
	CameraOnline  CameraState = "online"
	CameraOffline CameraState = "offline"
)

// Camera là bản chiếu tối thiểu của một camera để relay stream.
// Nguồn sự thật về camera là Control Plane, không phải bảng này.
type Camera struct {
	ID          string
	ExtID       string
	Code        string
	StreamURL   string
	LastState   CameraState
	LastStateAt *time.Time
	CreatedAt   time.Time
}

// CamerasRepo đọc/ghi bảng cameras.
type CamerasRepo struct{ db *DB }

// NewCamerasRepo tạo repository.
func NewCamerasRepo(db *DB) *CamerasRepo { return &CamerasRepo{db: db} }

// Upsert tạo mới hoặc cập nhật camera theo ext_id.
// Trả về camera sau khi ghi và `created` cho biết đây là row mới hay không.
//
// Không đụng tới last_state: trạng thái sống/chết do reconciler quản, việc
// Control Plane cập nhật `code` hay `stream_url` không được reset nó.
func (r *CamerasRepo) Upsert(ctx context.Context, extID, code, streamURL string) (cam Camera, created bool, err error) {
	const q = `
INSERT INTO cameras (ext_id, code, stream_url)
VALUES ($1, $2, $3)
ON CONFLICT (ext_id) DO UPDATE
   SET code = EXCLUDED.code, stream_url = EXCLUDED.stream_url
RETURNING id, ext_id, code, stream_url, last_state, last_state_at, created_at,
          (xmax = 0) AS created`
	err = r.db.Pool.QueryRow(ctx, q, extID, code, streamURL).Scan(
		&cam.ID, &cam.ExtID, &cam.Code, &cam.StreamURL,
		&cam.LastState, &cam.LastStateAt, &cam.CreatedAt, &created)
	if err != nil {
		return Camera{}, false, fmt.Errorf("upsert camera %q: %w", extID, err)
	}
	return cam, created, nil
}

// GetByExtID đọc một camera theo ext_id.
func (r *CamerasRepo) GetByExtID(ctx context.Context, extID string) (Camera, error) {
	const q = `
SELECT id, ext_id, code, stream_url, last_state, last_state_at, created_at
  FROM cameras WHERE ext_id = $1`
	var c Camera
	err := r.db.Pool.QueryRow(ctx, q, extID).Scan(
		&c.ID, &c.ExtID, &c.Code, &c.StreamURL, &c.LastState, &c.LastStateAt, &c.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Camera{}, ErrNotFound
	}
	if err != nil {
		return Camera{}, fmt.Errorf("đọc camera %q: %w", extID, err)
	}
	return c, nil
}

// List trả về toàn bộ camera. Reconciler gọi hàm này mỗi chu kỳ.
func (r *CamerasRepo) List(ctx context.Context) ([]Camera, error) {
	const q = `
SELECT id, ext_id, code, stream_url, last_state, last_state_at, created_at
  FROM cameras ORDER BY ext_id`
	rows, err := r.db.Pool.Query(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("liệt kê cameras: %w", err)
	}
	defer rows.Close()

	var out []Camera
	for rows.Next() {
		var c Camera
		if err := rows.Scan(&c.ID, &c.ExtID, &c.Code, &c.StreamURL,
			&c.LastState, &c.LastStateAt, &c.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// SetState ghi trạng thái mới. Chỉ cập nhật khi trạng thái thực sự đổi, để
// last_state_at phản ánh đúng thời điểm CHUYỂN trạng thái — nếu ghi đè mỗi chu
// kỳ 2s thì không đo được độ dài khoảng mất kết nối.
func (r *CamerasRepo) SetState(ctx context.Context, extID string, state CameraState, at time.Time) error {
	const q = `
UPDATE cameras SET last_state = $2, last_state_at = $3
 WHERE ext_id = $1 AND last_state IS DISTINCT FROM $2`
	if _, err := r.db.Pool.Exec(ctx, q, extID, string(state), at); err != nil {
		return fmt.Errorf("ghi trạng thái camera %q: %w", extID, err)
	}
	return nil
}
