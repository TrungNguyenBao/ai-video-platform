// Package config nạp và kiểm tra cấu hình từ biến môi trường.
//
// Nguyên tắc: fail fast. Service từ chối khởi động khi thiếu cấu hình bắt buộc
// hoặc khi secret còn là giá trị placeholder — thà chết lúc start còn hơn chạy
// với secret 'changeme' suốt nhiều tuần.
package config

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// minSecretLen là độ dài tối thiểu cho SIGNING_SECRET và INTERNAL_HOOK_SECRET.
// 32 byte ngẫu nhiên là mức tối thiểu hợp lý cho HMAC-SHA256.
const minSecretLen = 32

// placeholderSecrets là các giá trị mẫu thường bị quên đổi khi deploy.
// So sánh không phân biệt hoa thường.
var placeholderSecrets = []string{
	"changeme", "change-me", "secret", "password", "todo", "xxx",
	"replace-me", "your-secret-here", "insecure",
}

// Config là toàn bộ cấu hình runtime của media-api.
type Config struct {
	// HTTP listeners
	HTTPAddr     string // public API, phục vụ /media/* — mặc định :8080
	InternalAddr string // /internal/*, /metrics, /healthz — mặc định :8081

	// Database
	DBDSN string

	// MediaMTX
	MediaMTXAPIURL     string // control API, vd http://localhost:9997
	MediaMTXPublicHost string // host browser dùng để kết nối media, vd media.retail.local

	// media-files (Caddy) — phục vụ byte snapshot/export
	MediaFilesPublicHost string

	// Auth
	JWTPublicKeyPath   string
	JWTIssuer          string
	JWTAudience        string
	SigningSecret      []byte // ký signed URL
	InternalHookSecret string // bảo vệ /internal/*

	// Storage
	StorageRoot          string // đường dẫn trên HOST, vd D:\media\storage
	StorageContainerRoot string // đường dẫn tương ứng trong container MediaMTX, vd /recordings

	// CameraHostAllowlist giới hạn host mà `stream_url` được phép trỏ tới.
	// Rỗng = cho phép mọi host công cộng (loopback/link-local vẫn luôn bị chặn).
	CameraHostAllowlist []*net.IPNet

	// MediaPublicScheme là scheme browser dùng để tới media edge.
	// POC chạy http; production PHẢI là https (token nằm trong query string).
	MediaPublicScheme string

	// LiveURLTTL là hạn của signed URL xem trực tiếp.
	LiveURLTTL time.Duration

	// Vận hành
	ShutdownTimeout time.Duration
}

// Load đọc cấu hình từ môi trường và kiểm tra tính hợp lệ.
// Trả về lỗi gộp mô tả TẤT CẢ vấn đề tìm được, thay vì dừng ở lỗi đầu tiên —
// người deploy sửa một lượt thay vì chạy lại 5 lần.
func Load() (*Config, error) {
	var problems []string

	cfg := &Config{
		HTTPAddr:             envDefault("HTTP_ADDR", ":8080"),
		InternalAddr:         envDefault("INTERNAL_ADDR", ":8081"),
		DBDSN:                os.Getenv("DB_DSN"),
		MediaMTXAPIURL:       envDefault("MEDIAMTX_API_URL", "http://localhost:9997"),
		MediaMTXPublicHost:   os.Getenv("MEDIAMTX_PUBLIC_HOST"),
		MediaFilesPublicHost: os.Getenv("MEDIA_FILES_PUBLIC_HOST"),
		JWTPublicKeyPath:     os.Getenv("JWT_PUBLIC_KEY_PATH"),
		JWTIssuer:            os.Getenv("JWT_ISSUER"),
		JWTAudience:          os.Getenv("JWT_AUDIENCE"),
		InternalHookSecret:   os.Getenv("INTERNAL_HOOK_SECRET"),
		StorageRoot:          os.Getenv("STORAGE_ROOT"),
		StorageContainerRoot: envDefault("STORAGE_CONTAINER_ROOT", "/recordings"),
	}

	// --- Bắt buộc, không có mặc định hợp lý ---
	problems = appendIfEmpty(problems, "DB_DSN", cfg.DBDSN)
	problems = appendIfEmpty(problems, "MEDIAMTX_PUBLIC_HOST", cfg.MediaMTXPublicHost)
	problems = appendIfEmpty(problems, "MEDIA_FILES_PUBLIC_HOST", cfg.MediaFilesPublicHost)
	problems = appendIfEmpty(problems, "JWT_PUBLIC_KEY_PATH", cfg.JWTPublicKeyPath)
	// Đọc thật, không chỉ kiểm tra khác rỗng. Khóa thiếu mà chỉ phát hiện lúc verify
	// JWT đầu tiên nghĩa là lỗi lộ ra dưới dạng 500 trên request thật của người dùng,
	// thay vì lỗi khởi động rõ ràng.
	if cfg.JWTPublicKeyPath != "" {
		if err := checkReadableFile(cfg.JWTPublicKeyPath); err != nil {
			problems = append(problems,
				fmt.Sprintf("JWT_PUBLIC_KEY_PATH %q: %v", cfg.JWTPublicKeyPath, err))
		}
	}
	problems = appendIfEmpty(problems, "JWT_ISSUER", cfg.JWTIssuer)
	problems = appendIfEmpty(problems, "JWT_AUDIENCE", cfg.JWTAudience)
	problems = appendIfEmpty(problems, "STORAGE_ROOT", cfg.StorageRoot)

	// --- Secrets ---
	signing := os.Getenv("SIGNING_SECRET")
	if err := validateSecret("SIGNING_SECRET", signing); err != nil {
		problems = append(problems, err.Error())
	} else {
		cfg.SigningSecret = []byte(signing)
	}
	if err := validateSecret("INTERNAL_HOOK_SECRET", cfg.InternalHookSecret); err != nil {
		problems = append(problems, err.Error())
	}
	if signing != "" && signing == cfg.InternalHookSecret {
		problems = append(problems,
			"SIGNING_SECRET và INTERNAL_HOOK_SECRET phải khác nhau: dùng chung khiến "+
				"rò rỉ một cái là mất cả hai, và không xoay được độc lập")
	}

	// --- MediaMTX API URL phải parse được ---
	if u, err := url.Parse(cfg.MediaMTXAPIURL); err != nil || u.Scheme == "" || u.Host == "" {
		problems = append(problems, fmt.Sprintf(
			"MEDIAMTX_API_URL không hợp lệ (%q): cần dạng http://host:port", cfg.MediaMTXAPIURL))
	}

	// --- Storage root phải tồn tại và ghi được ---
	if cfg.StorageRoot != "" {
		abs, err := filepath.Abs(cfg.StorageRoot)
		if err != nil {
			problems = append(problems, fmt.Sprintf("STORAGE_ROOT không resolve được: %v", err))
		} else {
			cfg.StorageRoot = abs
			if err := checkWritableDir(abs); err != nil {
				problems = append(problems, fmt.Sprintf("STORAGE_ROOT %q: %v", abs, err))
			}
		}
	}

	// --- Container root phải là đường dẫn tuyệt đối kiểu Unix ---
	if !strings.HasPrefix(cfg.StorageContainerRoot, "/") {
		problems = append(problems, fmt.Sprintf(
			"STORAGE_CONTAINER_ROOT phải là đường dẫn tuyệt đối kiểu Unix (bắt đầu bằng /), nhận %q",
			cfg.StorageContainerRoot))
	}

	// --- Allowlist host camera (chống SSRF qua stream_url) ---
	nets, err := parseCIDRList(os.Getenv("CAMERA_HOST_ALLOWLIST"))
	if err != nil {
		problems = append(problems, err.Error())
	}
	cfg.CameraHostAllowlist = nets

	// --- Scheme public ---
	cfg.MediaPublicScheme = envDefault("MEDIA_PUBLIC_SCHEME", "http")
	if cfg.MediaPublicScheme != "http" && cfg.MediaPublicScheme != "https" {
		problems = append(problems, fmt.Sprintf(
			"MEDIA_PUBLIC_SCHEME phải là http hoặc https, nhận %q", cfg.MediaPublicScheme))
	}

	// --- TTL signed URL ---
	ttl, err := parseDurationDefault("LIVE_URL_TTL", 5*time.Minute)
	if err != nil {
		problems = append(problems, err.Error())
	}
	if ttl <= 0 || ttl > time.Hour {
		problems = append(problems, fmt.Sprintf(
			"LIVE_URL_TTL phải trong khoảng (0, 1h], nhận %s: TTL dài làm cửa sổ "+
				"phát lại token rộng ra tương ứng", ttl))
	}
	cfg.LiveURLTTL = ttl

	// --- Shutdown timeout ---
	d, err := parseDurationDefault("SHUTDOWN_TIMEOUT", 15*time.Second)
	if err != nil {
		problems = append(problems, err.Error())
	}
	if d <= 0 {
		problems = append(problems, fmt.Sprintf("SHUTDOWN_TIMEOUT phải dương, nhận %s", d))
	}
	cfg.ShutdownTimeout = d

	if len(problems) > 0 {
		return nil, fmt.Errorf("cấu hình không hợp lệ:\n  - %s", strings.Join(problems, "\n  - "))
	}
	return cfg, nil
}

// validateSecret kiểm tra secret đủ dài và không phải placeholder.
func validateSecret(name, v string) error {
	if v == "" {
		return fmt.Errorf("%s bắt buộc phải đặt", name)
	}
	if len(v) < minSecretLen {
		return fmt.Errorf("%s quá ngắn (%d byte, tối thiểu %d): dùng `openssl rand -base64 32`",
			name, len(v), minSecretLen)
	}
	low := strings.ToLower(v)
	for _, p := range placeholderSecrets {
		if strings.Contains(low, p) {
			return fmt.Errorf("%s chứa giá trị placeholder %q — đổi thành secret thật", name, p)
		}
	}
	return nil
}

// checkWritableDir xác nhận path là thư mục và ghi được, bằng cách ghi thử một file tạm.
// Kiểm tra quyền qua bit permission không đáng tin trên Windows.
func checkWritableDir(dir string) error {
	info, err := os.Stat(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return errors.New("không tồn tại")
		}
		return err
	}
	if !info.IsDir() {
		return errors.New("không phải thư mục")
	}
	f, err := os.CreateTemp(dir, ".writecheck-*")
	if err != nil {
		return fmt.Errorf("không ghi được: %w", err)
	}
	name := f.Name()
	f.Close()
	return os.Remove(name)
}

// parseCIDRList parse danh sách CIDR phân tách bằng dấu phẩy.
// Chuỗi rỗng trả về nil — nghĩa là không giới hạn theo allowlist.
func parseCIDRList(raw string) ([]*net.IPNet, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	var out []*net.IPNet
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		_, n, err := net.ParseCIDR(part)
		if err != nil {
			return nil, fmt.Errorf("CAMERA_HOST_ALLOWLIST: %q không phải CIDR hợp lệ "+
				"(ví dụ đúng: 10.0.0.0/8,192.168.1.0/24)", part)
		}
		out = append(out, n)
	}
	return out, nil
}

// checkReadableFile xác nhận path là file thường và đọc được.
func checkReadableFile(p string) error {
	info, err := os.Stat(p)
	if err != nil {
		if os.IsNotExist(err) {
			return errors.New("không tồn tại")
		}
		return err
	}
	if info.IsDir() {
		return errors.New("là thư mục, cần một file")
	}
	f, err := os.Open(p)
	if err != nil {
		return fmt.Errorf("không đọc được: %w", err)
	}
	return f.Close()
}

func envDefault(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func appendIfEmpty(problems []string, name, v string) []string {
	if strings.TrimSpace(v) == "" {
		return append(problems, name+" bắt buộc phải đặt")
	}
	return problems
}

func parseDurationDefault(key string, def time.Duration) (time.Duration, error) {
	v := os.Getenv(key)
	if v == "" {
		return def, nil
	}
	// Cho phép cả "15s" lẫn "15" (giây).
	if d, err := time.ParseDuration(v); err == nil {
		return d, nil
	}
	if n, err := strconv.Atoi(v); err == nil {
		return time.Duration(n) * time.Second, nil
	}
	return def, fmt.Errorf("%s không parse được (%q): dùng dạng như 15s", key, v)
}
