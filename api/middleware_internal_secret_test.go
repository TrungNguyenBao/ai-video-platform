package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func okHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("reached"))
	})
}

func TestRequireInternalSecret(t *testing.T) {
	const secret = "correct-horse-battery-staple-32ch"

	cases := []struct {
		name   string
		header string
		set    bool
		want   int
	}{
		{"secret đúng", secret, true, http.StatusOK},
		{"thiếu header", "", false, http.StatusUnauthorized},
		{"header rỗng", "", true, http.StatusUnauthorized},
		{"secret sai", "wrong-secret-value-padded-to-32ch", true, http.StatusUnauthorized},
		{"tiền tố đúng", secret[:16], true, http.StatusUnauthorized},
		{"thừa ký tự", secret + "x", true, http.StatusUnauthorized},
	}

	h := RequireInternalSecret(secret, okHandler())
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/internal/auth", nil)
			if c.set {
				req.Header.Set(InternalSecretHeader, c.header)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Code != c.want {
				t.Errorf("status = %d, want %d", rec.Code, c.want)
			}
			if c.want != http.StatusOK && rec.Body.String() == "reached" {
				t.Error("handler được gọi dù secret sai")
			}
		})
	}
}

func TestRequireInternalSecret_AcceptsQueryParam(t *testing.T) {
	// Đường MediaMTX phải dùng: nó không đặt được custom header, chỉ cấu hình
	// được authHTTPAddress. Đo ở spike P0: MediaMTX gửi nguyên URL kèm query.
	const secret = "correct-horse-battery-staple-32ch"
	h := RequireInternalSecret(secret, okHandler())

	cases := []struct {
		name  string
		query string
		want  int
	}{
		{"query đúng", "?" + InternalSecretQueryParam + "=" + secret, http.StatusOK},
		{"query sai", "?" + InternalSecretQueryParam + "=nope", http.StatusUnauthorized},
		{"không có query", "", http.StatusUnauthorized},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/internal/auth"+c.query, nil)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != c.want {
				t.Errorf("status = %d, want %d", rec.Code, c.want)
			}
		})
	}
}

func TestRequireInternalSecret_HeaderTakesPrecedenceOverQuery(t *testing.T) {
	// Header sai + query đúng phải bị TỪ CHỐI. Nếu fallback sang query khi header
	// có mặt nhưng sai, một caller cấu hình nhầm sẽ lọt qua một cách âm thầm.
	const secret = "correct-horse-battery-staple-32ch"
	h := RequireInternalSecret(secret, okHandler())

	req := httptest.NewRequest(http.MethodPost, "/internal/auth?"+InternalSecretQueryParam+"="+secret, nil)
	req.Header.Set(InternalSecretHeader, "wrong")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Errorf("header sai + query đúng = %d, phải là 401", rec.Code)
	}
}

func TestRequireInternalSecret_DoesNotEchoSecret(t *testing.T) {
	// Body lỗi không được phản chiếu giá trị nhận được — nó có thể là secret thật
	// bị gõ nhầm chỗ, và endpoint này vốn đã là oracle.
	h := RequireInternalSecret("the-real-secret-value-padded-32c", okHandler())
	req := httptest.NewRequest(http.MethodPost, "/internal/auth", nil)
	req.Header.Set(InternalSecretHeader, "attacker-guess-12345")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	body := rec.Body.String()
	for _, leak := range []string{"attacker-guess-12345", "the-real-secret-value-padded-32c"} {
		if len(body) > 0 && containsStr(body, leak) {
			t.Errorf("body lỗi lộ %q: %q", leak, body)
		}
	}
}

func containsStr(h, n string) bool {
	for i := 0; i+len(n) <= len(h); i++ {
		if h[i:i+len(n)] == n {
			return true
		}
	}
	return false
}
