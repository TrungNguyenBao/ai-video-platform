package api

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"

	"github.com/ai-retail/ai-video-platform/auth"
	"github.com/ai-retail/ai-video-platform/gateway"
	"github.com/ai-retail/ai-video-platform/metadata"
)

// mediaMTXAuthRequest là body MediaMTX gửi cho auth hook.
//
// Hình dạng này được GHI LẠI NGUYÊN VĂN ở spike P0, không phải suy đoán từ tài
// liệu. Xem plans/reports/spike-260725-mediamtx-capability-report.md.
//
// CẢNH BÁO: trường `Token` LUÔN RỖNG dù URL có `?token=xxx`. Nó dành cho chế độ
// JWT riêng của MediaMTX. Token của ta phải lấy từ `Query`. Đọc `Token` sẽ khiến
// mọi request bị từ chối với nguyên nhân rất khó lần ra.
type mediaMTXAuthRequest struct {
	Action   string `json:"action"`   // "read" cho live, "playback" cho :9996
	Path     string `json:"path"`     // tên MediaMTX path, vd mp_cam-1
	Protocol string `json:"protocol"` // webrtc | hls | "" (playback)
	Query    string `json:"query"`    // chuỗi query thô — token nằm ở đây
	IP       string `json:"ip"`
	User     string `json:"user"`
	Password string `json:"password"`
	Token    string `json:"token"` // luôn rỗng — xem ghi chú trên
}

// InternalAuthHandler xác thực signed URL thay cho MediaMTX và media-files.
type InternalAuthHandler struct {
	signer   *auth.SignedURLSigner
	sessions *metadata.SessionsRepo
}

// NewInternalAuthHandler tạo handler.
func NewInternalAuthHandler(s *auth.SignedURLSigner, sess *metadata.SessionsRepo) *InternalAuthHandler {
	return &InternalAuthHandler{signer: s, sessions: sess}
}

// ServeHTTP kiểm tra một lần truy cập media.
//
// Trả 200 để cho phép, 401 để từ chối. MediaMTX và Caddy chỉ hiểu hai kết quả đó.
//
// Fail closed ở MỌI nhánh lỗi: body hỏng, thiếu token, chữ ký sai, phiên đã thu
// hồi, DB không đọc được — tất cả đều 401. Một nhánh lỡ trả 200 là mở toàn bộ
// kho media.
func (h *InternalAuthHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req mediaMTXAuthRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
		slog.Warn("auth hook: body không đọc được", "err", err)
		w.WriteHeader(http.StatusUnauthorized)
		return
	}

	action, ok := actionFor(req.Action)
	if !ok {
		slog.Warn("auth hook: action không nhận diện được", "action", req.Action, "path", req.Path)
		w.WriteHeader(http.StatusUnauthorized)
		return
	}

	// Token nằm trong query, KHÔNG phải trường Token (luôn rỗng).
	token := tokenFromQuery(req.Query)
	if token == "" {
		slog.Warn("auth hook: thiếu token", "path", req.Path, "protocol", req.Protocol)
		w.WriteHeader(http.StatusUnauthorized)
		return
	}

	streamID, err := h.signer.Verify(token, req.Path, action)
	if err != nil {
		// Lý do chỉ vào log; MediaMTX chỉ cần biết cho hay không.
		slog.Warn("auth hook: token không hợp lệ",
			"path", req.Path, "protocol", req.Protocol, "ip", req.IP, "reason", err)
		w.WriteHeader(http.StatusUnauthorized)
		return
	}

	// Chữ ký hợp lệ chưa đủ: phiên phải còn sống. Đây là thứ khiến signed URL
	// thu hồi được thay vì phải chờ hết hạn.
	camExtID, err := h.sessions.CheckUsable(r.Context(), streamID)
	if err != nil {
		lvl := slog.LevelWarn
		if !errors.Is(err, metadata.ErrSessionUnusable) {
			lvl = slog.LevelError // lỗi DB, không phải token xấu
		}
		slog.Log(r.Context(), lvl, "auth hook: phiên không dùng được",
			"stream_id", streamID, "path", req.Path, "err", err)
		w.WriteHeader(http.StatusUnauthorized)
		return
	}

	// Phòng thủ chiều sâu: path trong token phải khớp camera của phiên. Chặn
	// trường hợp token bị ký nhầm path do lỗi lập trình ở phase sau.
	if gateway.PathName(camExtID) != req.Path {
		slog.Error("auth hook: path trong token không khớp camera của phiên",
			"stream_id", streamID, "token_path", req.Path, "session_camera", camExtID)
		w.WriteHeader(http.StatusUnauthorized)
		return
	}

	w.WriteHeader(http.StatusOK)
}

// actionFor ánh xạ action của MediaMTX sang action trong token.
func actionFor(mtxAction string) (auth.Action, bool) {
	switch mtxAction {
	case "read": // WebRTC :8889 và HLS :8888
		return auth.ActionRead, true
	case "playback": // playback server :9996
		return auth.ActionPlayback, true
	default:
		// `publish`, `api`, `metrics` phải nằm trong authHTTPExclude, không tới đây.
		return "", false
	}
}

// tokenFromQuery tách token khỏi chuỗi query thô.
func tokenFromQuery(raw string) string {
	if raw == "" {
		return ""
	}
	v, err := url.ParseQuery(raw)
	if err != nil {
		return ""
	}
	return v.Get("token")
}
