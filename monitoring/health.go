// Package monitoring cung cấp health/readiness endpoint.
//
// Phân biệt rõ hai khái niệm:
//   - /healthz  — tiến trình còn sống. Luôn 200 khi HTTP server còn phục vụ.
//   - /readyz   — sẵn sàng nhận việc. 503 khi phụ thuộc (DB) không dùng được.
//
// Gộp hai cái làm một khiến orchestrator restart tiến trình khoẻ mạnh chỉ vì
// Postgres chớp một nhịp.
package monitoring

import (
	"context"
	"encoding/json"
	"net/http"
	"time"
)

// Checker là một phụ thuộc có thể kiểm tra tình trạng.
type Checker interface {
	Ping(ctx context.Context) error
}

// Health gom các phụ thuộc cần kiểm tra cho readiness.
type Health struct {
	deps    map[string]Checker
	timeout time.Duration
}

// NewHealth tạo handler health với danh sách phụ thuộc.
func NewHealth(deps map[string]Checker) *Health {
	return &Health{deps: deps, timeout: 3 * time.Second}
}

// LivenessHandler trả 200 nếu tiến trình còn phục vụ được request.
// Không kiểm tra phụ thuộc — đó là việc của readiness.
func (h *Health) LivenessHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	}
}

// ReadinessHandler kiểm tra mọi phụ thuộc; 503 nếu bất kỳ cái nào hỏng.
//
// Body liệt kê từng phụ thuộc kèm lỗi để chẩn đoán không cần đọc log —
// nhưng lỗi ở đây có thể chứa DSN, nên endpoint này chỉ mở trên port nội bộ.
func (h *Health) ReadinessHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), h.timeout)
		defer cancel()

		results := make(map[string]string, len(h.deps))
		ready := true
		for name, dep := range h.deps {
			if err := dep.Ping(ctx); err != nil {
				results[name] = "error: " + err.Error()
				ready = false
				continue
			}
			results[name] = "ok"
		}

		status := http.StatusOK
		state := "ready"
		if !ready {
			status = http.StatusServiceUnavailable
			state = "not ready"
		}
		writeJSON(w, status, map[string]any{"status": state, "checks": results})
	}
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
