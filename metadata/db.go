// Package metadata quản lý kết nối Postgres và các repository đọc/ghi metadata.
//
// Ranh giới: package này chỉ chạm metadata và đường dẫn file. Byte video/ảnh
// không bao giờ đi qua đây.
package metadata

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// DB bọc connection pool tới Postgres.
type DB struct {
	Pool *pgxpool.Pool
}

// Open mở pool và xác minh kết nối bằng một Ping thật.
//
// Ping ngay lúc mở là có chủ đích: pgxpool khởi tạo lazy, nên không Ping thì
// lỗi DSN sai hoặc DB chưa lên sẽ chỉ lộ ra ở request đầu tiên của người dùng.
func Open(ctx context.Context, dsn string) (*DB, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("parse DB_DSN: %w", err)
	}

	// Ép UTC ở tầng kết nối. Toàn hệ thống chạy UTC (xem plan: lệch timezone
	// khiến expires_at sai và retention xoá sớm — mất dữ liệu không hồi phục).
	if cfg.ConnConfig.RuntimeParams == nil {
		cfg.ConnConfig.RuntimeParams = map[string]string{}
	}
	cfg.ConnConfig.RuntimeParams["timezone"] = "UTC"

	cfg.MaxConns = 10
	cfg.MinConns = 1
	cfg.MaxConnLifetime = time.Hour
	cfg.MaxConnIdleTime = 30 * time.Minute
	cfg.HealthCheckPeriod = time.Minute

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("mở pool: %w", err)
	}

	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := pool.Ping(pingCtx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping Postgres: %w", err)
	}
	return &DB{Pool: pool}, nil
}

// Close đóng pool.
func (db *DB) Close() {
	if db != nil && db.Pool != nil {
		db.Pool.Close()
	}
}

// Ping kiểm tra kết nối còn sống — dùng cho /readyz.
func (db *DB) Ping(ctx context.Context) error {
	return db.Pool.Ping(ctx)
}

// VerifyUTC xác nhận phiên Postgres thực sự đang ở UTC.
//
// Tồn tại vì cấu hình timezone có thể bị ghi đè bởi postgresql.conf, biến môi
// trường container, hay ALTER DATABASE. Phát hiện lúc khởi động rẻ hơn nhiều
// so với phát hiện sau khi retention đã xoá nhầm vài nghìn segment.
func (db *DB) VerifyUTC(ctx context.Context) error {
	var tz string
	if err := db.Pool.QueryRow(ctx, "SHOW timezone").Scan(&tz); err != nil {
		return fmt.Errorf("đọc timezone: %w", err)
	}
	if tz != "UTC" {
		return fmt.Errorf("timezone Postgres là %q, phải là UTC", tz)
	}
	return nil
}
