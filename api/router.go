package api

import (
	"net/http"

	"github.com/ai-retail/ai-video-platform/auth"
)

// PublicDeps là các phụ thuộc router public cần.
type PublicDeps struct {
	Verifier          *auth.Verifier
	Cameras           *CamerasHandler
	Live              *LiveHandler
	RecordingPolicies *RecordingPoliciesHandler
	WS                http.HandlerFunc
}

// basePath là tiền tố của mọi route public.
//
// openapi-media.yaml khai server là `https://media.retail.local/media`, và
// CLAUDE.md viết `GET /media/live/{cameraId}`. Go thấy đường dẫn đầy đủ nên mux
// phải mang tiền tố này; trong OpenAPI thì không, vì server URL đã chứa nó.
const basePath = "/media"

// NewPublicMux dựng router cho API công khai.
//
// Mọi route ở đây đều sau JWT. Không có route nào không xác thực — health và
// endpoint nội bộ nằm trên listener riêng.
func NewPublicMux(d PublicDeps) http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("PUT "+basePath+"/cameras/{cameraId}", d.Cameras.Upsert)
	mux.HandleFunc("GET "+basePath+"/live/{cameraId}", d.Live.Get)
	mux.HandleFunc("PUT "+basePath+"/recording-policies/{cameraId}", d.RecordingPolicies.Put)
	mux.HandleFunc("GET "+basePath+"/ws", d.WS)

	// Bắt mọi thứ còn lại để trả lỗi đúng định dạng contract thay vì trang 404
	// mặc định của Go.
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "not_found", "endpoint không tồn tại")
	})

	// Rate limit TRƯỚC JWT: verify chữ ký RSA tốn CPU, nên để nó sau giới hạn
	// thì một luồng token rác không biến thành tấn công cạn CPU.
	// 20 req/s, burst 40 — thoải mái cho Control Plane, chặn được dò tự động.
	return RateLimit(20, 40, RequireJWT(d.Verifier, mux))
}
