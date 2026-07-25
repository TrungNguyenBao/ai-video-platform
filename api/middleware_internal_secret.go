// Package api chứa HTTP router và middleware.
package api

import (
	"crypto/subtle"
	"log/slog"
	"net/http"
)

// InternalSecretHeader là header mà mọi caller của /internal/* phải gửi.
const InternalSecretHeader = "X-Internal-Secret"

// RequireInternalSecret chặn mọi request tới /internal/* không mang đúng secret.
//
// Đây là biện pháp bảo vệ DUY NHẤT cho các endpoint nội bộ. Không dựa vào network
// binding: MediaMTX và Caddy chạy trong container nên listener phải bind 0.0.0.0,
// và "chỉ mạng nội bộ mới tới được" là một giả định, không phải một kiểm soát.
//
// So sánh constant-time: endpoint này chính là oracle mà kẻ tấn công cần để
// brute-force. So sánh thường rò rỉ độ dài tiền tố khớp qua thời gian phản hồi.
func RequireInternalSecret(secret string, next http.Handler) http.Handler {
	want := []byte(secret)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := []byte(r.Header.Get(InternalSecretHeader))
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
