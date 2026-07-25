package metadata

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// SessionState là vòng đời một phiên xem.
type SessionState string

const (
	SessionInitializing SessionState = "initializing"
	SessionOnline       SessionState = "online"
	SessionOffline      SessionState = "offline"
)

// StreamSession là một lần cấp quyền xem, không phải trạng thái camera.
//
// Liveness camera nằm ở cameras.last_state — trộn hai thứ vào bảng này khiến
// reconciler và việc cấp session đá nhau (xem migration 0002).
type StreamSession struct {
	ID        string
	CameraID  string
	Protocol  string
	State     SessionState
	ExpiresAt time.Time
}

// AuditEntry ghi lại một lần cấp signed URL.
type AuditEntry struct {
	Subject    string
	Action     string
	Protocol   string
	RemoteAddr string
}

// SessionsRepo quản lý stream_sessions và signed_url_audits.
type SessionsRepo struct{ db *DB }

// NewSessionsRepo tạo repository.
func NewSessionsRepo(db *DB) *SessionsRepo { return &SessionsRepo{db: db} }

// Issue tạo phiên mới VÀ ghi audit trong cùng một transaction.
//
// Cùng transaction là bắt buộc: CLAUDE.md yêu cầu audit mọi lần cấp phát. Tách
// ra hai lệnh riêng thì một lỗi giữa chừng sẽ để lại phiên dùng được mà không có
// vết audit — đúng trường hợp mà audit tồn tại để bắt.
// streamID do caller sinh và truyền vào: token phải được ký TRƯỚC khi ghi DB,
// nếu không một lỗi ký sẽ để lại phiên sống cho URL chưa từng trao đi.
func (r *SessionsRepo) Issue(
	ctx context.Context, streamID, cameraID, protocol string, ttl time.Duration, a AuditEntry,
) (StreamSession, error) {
	tx, err := r.db.Pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return StreamSession{}, fmt.Errorf("mở transaction cấp phiên: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op sau Commit

	expiresAt := time.Now().UTC().Add(ttl)
	var s StreamSession
	err = tx.QueryRow(ctx, `
INSERT INTO stream_sessions (id, camera_id, protocol, state, expires_at)
VALUES ($1, $2, $3, 'initializing', $4)
RETURNING id, camera_id, protocol, state, expires_at`,
		streamID, cameraID, protocol, expiresAt,
	).Scan(&s.ID, &s.CameraID, &s.Protocol, &s.State, &s.ExpiresAt)
	if err != nil {
		return StreamSession{}, fmt.Errorf("tạo stream session: %w", err)
	}

	if _, err := tx.Exec(ctx, `
INSERT INTO signed_url_audits
       (stream_id, camera_id, subject, action, protocol, remote_addr, expires_at)
VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		s.ID, cameraID, a.Subject, a.Action, a.Protocol, a.RemoteAddr, expiresAt,
	); err != nil {
		return StreamSession{}, fmt.Errorf("ghi audit cấp phát: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return StreamSession{}, fmt.Errorf("commit cấp phiên: %w", err)
	}
	return s, nil
}

// ErrSessionUnusable trả về khi phiên không tồn tại, đã hết hạn, hoặc đã thu hồi.
//
// Gộp ba trường hợp làm một: caller là /internal/auth, và phân biệt chúng cho
// người gọi là cho kẻ dò token thêm thông tin.
var ErrSessionUnusable = errors.New("phiên không dùng được")

// CheckUsable xác nhận phiên còn dùng được và trả về path camera tương ứng.
//
// Đây là thứ biến signed URL từ "không thu hồi được" thành "thu hồi được": đổi
// state của phiên là vô hiệu hoá token ngay lập tức, không cần chờ hết hạn.
func (r *SessionsRepo) CheckUsable(ctx context.Context, streamID string) (cameraExtID string, err error) {
	err = r.db.Pool.QueryRow(ctx, `
SELECT c.ext_id
  FROM stream_sessions s
  JOIN cameras c ON c.id = s.camera_id
 WHERE s.id = $1
   AND s.state IN ('initializing','online')
   AND (s.expires_at IS NULL OR s.expires_at > now())`,
		streamID,
	).Scan(&cameraExtID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrSessionUnusable
	}
	if err != nil {
		return "", fmt.Errorf("kiểm tra phiên: %w", err)
	}
	return cameraExtID, nil
}

// Revoke vô hiệu hoá một phiên ngay lập tức.
func (r *SessionsRepo) Revoke(ctx context.Context, streamID string) error {
	_, err := r.db.Pool.Exec(ctx,
		`UPDATE stream_sessions SET state = 'offline' WHERE id = $1`, streamID)
	if err != nil {
		return fmt.Errorf("thu hồi phiên %q: %w", streamID, err)
	}
	return nil
}

// CountActive đếm phiên còn hiệu lực — dùng cho metrics ở phase sau.
func (r *SessionsRepo) CountActive(ctx context.Context) (int, error) {
	var n int
	err := r.db.Pool.QueryRow(ctx, `
SELECT count(*) FROM stream_sessions
 WHERE state IN ('initializing','online') AND expires_at > now()`).Scan(&n)
	return n, err
}
