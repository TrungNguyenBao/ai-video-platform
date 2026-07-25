// Package api chứa HTTP router và middleware.
package api

import (
	"crypto/subtle"
	"log/slog"
	"net/http"
)

// InternalSecretHeader là header caller gửi secret. Caddy dùng đường này
// (`header_up` trong forward_auth).
const InternalSecretHeader = "X-Internal-Secret"

// InternalSecretQueryParam là tham số query thay thế cho header.
//
// Tồn tại vì MediaMTX **không đặt được custom header** khi gọi auth hook — nó chỉ
// có một tuỳ chọn `authHTTPAddress`. Đo ở spike P0: MediaMTX gửi nguyên URL đã
// cấu hình, gồm cả query string. Nên cấu hình
//
//	authHTTPAddress: http://media-api:8081/internal/auth?s=<INTERNAL_HOOK_SECRET>
//
// là cách xác thực MediaMTX khả thi duy nhất mà không cần proxy trung gian.
const InternalSecretQueryParam = "s"

// RequireInternalSecret chặn mọi request tới /internal/* không mang đúng secret.
//
// Đây là biện pháp bảo vệ DUY NHẤT cho các endpoint nội bộ. Không dựa vào network
// binding: MediaMTX và Caddy chạy trong container nên listener phải bind 0.0.0.0,
// và "chỉ mạng nội bộ mới tới được" là một giả định, không phải một kiểm soát.
//
// Chấp nhận secret từ header HOẶC query param vì hai caller có khả năng khác nhau:
// Caddy đặt được header, MediaMTX thì không.
//
// So sánh constant-time: endpoint này chính là oracle mà kẻ tấn công cần để
// brute-force. So sánh thường rò rỉ độ dài tiền tố khớp qua thời gian phản hồi.
func RequireInternalSecret(secret string, next http.Handler) http.Handler {
	want := []byte(secret)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := []byte(r.Header.Get(InternalSecretHeader))
		if len(got) == 0 {
			got = []byte(r.URL.Query().Get(InternalSecretQueryParam))
		}
		if subtle.ConstantTimeCompare(got, want) != 1 {
			// Không log giá trị nhận được — nó có thể là secret thật bị gõ nhầm chỗ.
			slog.Warn("từ chối request nội bộ: secret sai hoặc thiếu",
				"path", r.URL.Path, "remote", r.RemoteAddr)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}
