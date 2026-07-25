package api

import (
	"errors"
	"log/slog"
	"net"
	"net/http"

	"github.com/ai-retail/ai-video-platform/internal/validate"
	"github.com/ai-retail/ai-video-platform/live"
	"github.com/ai-retail/ai-video-platform/metadata"
)

// LiveHandler cấp signed URL xem trực tiếp.
type LiveHandler struct{ issuer *live.Issuer }

// NewLiveHandler tạo handler.
func NewLiveHandler(i *live.Issuer) *LiveHandler { return &LiveHandler{issuer: i} }

// Get xử lý GET /media/live/{cameraId}.
func (h *LiveHandler) Get(w http.ResponseWriter, r *http.Request) {
	cameraID := r.PathValue("cameraId")
	if err := validate.CameraID(cameraID); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_camera_id", err.Error())
		return
	}

	proto := live.ProtocolWebRTC
	switch q := r.URL.Query().Get("protocol"); q {
	case "", "webrtc":
	case "hls":
		proto = live.ProtocolHLS
	default:
		writeError(w, http.StatusBadRequest, "invalid_protocol",
			"protocol chỉ nhận webrtc hoặc hls")
		return
	}

	claims, _ := ClaimsFrom(r.Context())
	subject := ""
	if claims != nil {
		subject = claims.Subject
	}

	sess, err := h.issuer.Issue(r.Context(), cameraID, proto, metadata.AuditEntry{
		Subject:    subject,
		RemoteAddr: clientIP(r),
	})
	switch {
	case errors.Is(err, live.ErrCameraNotFound):
		writeError(w, http.StatusNotFound, "not_found", "camera không tồn tại")
		return
	case errors.Is(err, live.ErrCameraOffline):
		writeError(w, http.StatusConflict, "camera_offline",
			"camera đang offline, không cấp phiên xem")
		return
	case err != nil:
		slog.Error("cấp phiên live thất bại", "camera_id", cameraID, "err", err)
		writeError(w, http.StatusInternalServerError, "internal", "không cấp được phiên")
		return
	}

	// KHÔNG log sess.URL — nó chứa token.
	slog.Info("đã cấp phiên live",
		"camera_id", cameraID, "stream_id", sess.StreamID, "protocol", sess.Protocol)
	writeJSON(w, http.StatusOK, sess)
}

// clientIP lấy địa chỉ client cho audit.
//
// Không tin X-Forwarded-For: POC không có proxy tin cậy phía trước, và một header
// giả mạo sẽ làm bẩn chính bản ghi audit dùng để điều tra.
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
