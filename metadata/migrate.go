package metadata

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/ai-retail/ai-video-platform/migrations"
	"github.com/jackc/pgx/v5"
)

// migrationLockID là khoá advisory cố định cho quá trình migrate.
// Giá trị tuỳ ý nhưng phải ổn định giữa các phiên bản binary.
const migrationLockID int64 = 8_262_025_001

// migrationsTable lưu migration đã áp dụng.
const migrationsTable = `
CREATE TABLE IF NOT EXISTS schema_migrations (
    version     TEXT PRIMARY KEY,
    checksum    TEXT NOT NULL,
    applied_at  TIMESTAMPTZ NOT NULL DEFAULT now()
)`

// Migrate áp dụng mọi migration chưa chạy, theo thứ tự tên file.
//
// Mỗi migration chạy trong transaction riêng: một migration hỏng không để lại
// nửa vời, và các migration trước đó vẫn được ghi nhận.
//
// Checksum được lưu và đối chiếu — sửa nội dung một migration đã áp dụng là lỗi
// nghiêm trọng (DB thật và file không còn khớp nhau), phải phát hiện chứ không
// im lặng bỏ qua.
func Migrate(ctx context.Context, db *DB) ([]string, error) {
	// Advisory lock trên connection riêng: hai instance khởi động cùng lúc (rebuild,
	// restart-loop chồng nhau) đều đọc schema_migrations rỗng và cùng chạy 0001;
	// kẻ thua chết với `relation "cameras" already exists` và không tự dậy lại.
	//
	// Lock theo SESSION nên phải giữ đúng một connection từ đầu tới cuối — lấy từ
	// pool rồi trả lại, không dùng pool trực tiếp.
	conn, err := db.Pool.Acquire(ctx)
	if err != nil {
		return nil, fmt.Errorf("lấy connection cho migration lock: %w", err)
	}
	defer conn.Release()

	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, migrationLockID); err != nil {
		return nil, fmt.Errorf("lấy migration lock: %w", err)
	}
	defer func() {
		// Dùng context riêng: nếu ctx đã bị huỷ, unlock vẫn phải chạy, nếu không
		// lock kẹt cho tới khi connection đóng.
		unlockCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if _, err := conn.Exec(unlockCtx, `SELECT pg_advisory_unlock($1)`, migrationLockID); err != nil {
			slog.Error("không nhả được migration lock", "err", err)
		}
	}()

	if _, err := conn.Exec(ctx, migrationsTable); err != nil {
		return nil, fmt.Errorf("tạo bảng schema_migrations: %w", err)
	}

	files, err := sqlFiles()
	if err != nil {
		return nil, err
	}

	applied, err := appliedMigrations(ctx, db)
	if err != nil {
		return nil, err
	}

	var ran []string
	for _, name := range files {
		body, err := migrations.FS.ReadFile(name)
		if err != nil {
			return ran, fmt.Errorf("đọc %s: %w", name, err)
		}
		sum := checksum(body)
		version := strings.TrimSuffix(name, ".sql")

		if prev, ok := applied[version]; ok {
			if prev != sum {
				// schema_migrations là bảng người vận hành nhìn thấy và sửa được;
				// một checksum ngắn/rỗng chèn tay không được làm panic tiến trình
				// thay vì hiện ra đúng thông báo chẩn đoán này.
				return ran, fmt.Errorf(
					"migration %s đã áp dụng nhưng nội dung file đã đổi "+
						"(checksum DB %s, file %s): DB và migration không còn khớp — "+
						"tạo migration mới thay vì sửa migration cũ",
					version, shortSum(prev), shortSum(sum))
			}
			continue
		}

		if err := applyOne(ctx, db, version, sum, string(body)); err != nil {
			return ran, err
		}
		ran = append(ran, version)
	}
	return ran, nil
}

// applyOne chạy một migration trong transaction.
func applyOne(ctx context.Context, db *DB, version, sum, body string) error {
	tx, err := db.Pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("bắt đầu transaction cho %s: %w", version, err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op sau Commit thành công

	if _, err := tx.Exec(ctx, body); err != nil {
		return fmt.Errorf("áp dụng %s: %w", version, err)
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO schema_migrations (version, checksum) VALUES ($1, $2)`,
		version, sum); err != nil {
		return fmt.Errorf("ghi nhận %s: %w", version, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit %s: %w", version, err)
	}
	return nil
}

// appliedMigrations đọc version→checksum đã áp dụng.
func appliedMigrations(ctx context.Context, db *DB) (map[string]string, error) {
	rows, err := db.Pool.Query(ctx, `SELECT version, checksum FROM schema_migrations`)
	if err != nil {
		return nil, fmt.Errorf("đọc schema_migrations: %w", err)
	}
	defer rows.Close()

	out := map[string]string{}
	for rows.Next() {
		var v, c string
		if err := rows.Scan(&v, &c); err != nil {
			return nil, err
		}
		out[v] = c
	}
	return out, rows.Err()
}

// sqlFiles liệt kê file .sql đã nhúng, sắp theo tên (0001 → 0002 → ...).
func sqlFiles() ([]string, error) {
	entries, err := fs.ReadDir(migrations.FS, ".")
	if err != nil {
		return nil, fmt.Errorf("đọc migrations nhúng: %w", err)
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	if len(names) == 0 {
		return nil, fmt.Errorf("không có migration nào được nhúng")
	}
	return names, nil
}

// shortSum rút gọn checksum cho thông báo lỗi, an toàn với chuỗi ngắn.
func shortSum(s string) string {
	if len(s) <= 12 {
		if s == "" {
			return "(rỗng)"
		}
		return s
	}
	return s[:12]
}

func checksum(b []byte) string {
	// Chuẩn hoá CRLF→LF để checksum không đổi theo cấu hình git autocrlf.
	normalized := strings.ReplaceAll(string(b), "\r\n", "\n")
	sum := sha256.Sum256([]byte(normalized))
	return hex.EncodeToString(sum[:])
}
