package api

import (
	"context"
	"log/slog"
	"net/http"
	"strings"

	"github.com/ai-retail/ai-video-platform/auth"
)

type ctxKey int

const claimsKey ctxKey = iota

// RequireJWT xác thực Bearer token trên mọi route public.
//
// Chỉ authentication, KHÔNG có authorization theo camera: JWT tối giản không mang
// scope camera. Lớp phân quyền theo camera duy nhất nằm ở signed URL (P2), nơi
// cameraId được ký vào payload.
func RequireJWT(v *auth.Verifier, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tok, ok := bearerToken(r)
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized",
				"thiếu header Authorization: Bearer <token>")
			return
		}

		claims, err := v.Verify(r.Context(), tok)
		if err != nil {
			// Lý do chi tiết chỉ vào log. Không log chính token — nó dùng lại được
			// cho tới khi hết hạn.
			slog.Warn("từ chối JWT", "path", r.URL.Path, "err", err)
			writeError(w, http.StatusUnauthorized, "unauthorized", "token không hợp lệ")
			return
		}

		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), claimsKey, claims)))
	})
}

// ClaimsFrom lấy claims đã xác thực từ context.
func ClaimsFrom(ctx context.Context) (*auth.Claims, bool) {
	c, ok := ctx.Value(claimsKey).(*auth.Claims)
	return c, ok
}

// bearerToken tách token khỏi header Authorization.
func bearerToken(r *http.Request) (string, bool) {
	h := r.Header.Get("Authorization")
	if h == "" {
		return "", false
	}
	const prefix = "bearer "
	if len(h) <= len(prefix) || !strings.EqualFold(h[:len(prefix)], prefix) {
		return "", false
	}
	tok := strings.TrimSpace(h[len(prefix):])
	return tok, tok != ""
}
