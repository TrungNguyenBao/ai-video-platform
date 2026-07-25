package api

import (
	"encoding/json"
	"log/slog"
	"net"
	"net/http"

	"github.com/ai-retail/ai-video-platform/internal/validate"
	"github.com/ai-retail/ai-video-platform/metadata"
	"github.com/ai-retail/ai-video-platform/recording"
)

// maxBodyBytes giới hạn thân request. Body camera chỉ vài trăm byte.
const maxBodyBytes = 64 << 10

// CamerasHandler phục vụ đăng ký camera từ Control Plane.
type CamerasHandler struct {
	repo      *metadata.CamerasRepo
	allowlist []*net.IPNet
}

// NewCamerasHandler tạo handler.
func NewCamerasHandler(repo *metadata.CamerasRepo, allowlist []*net.IPNet) *CamerasHandler {
	return &CamerasHandler{repo: repo, allowlist: allowlist}
}

type upsertCameraRequest struct {
	Code      string `json:"code"`
	StreamURL string `json:"streamUrl"`
}

type cameraResponse struct {
	CameraID  string  `json:"cameraId"`
	Code      string  `json:"code"`
	State     string  `json:"state"`
	CreatedAt string  `json:"createdAt"`
	StateAt   *string `json:"stateAt,omitempty"`
}

// Upsert xử lý PUT /media/cameras/{cameraId}.
//
// Idempotent: gọi lại với cùng dữ liệu không tạo row thứ hai và không tạo path
// MediaMTX thứ hai. Việc tạo path do reconciler lo ở chu kỳ kế tiếp — handler
// chỉ ghi ý định vào DB, giữ đường ghi ngắn và không phụ thuộc MediaMTX đang sống.
func (h *CamerasHandler) Upsert(w http.ResponseWriter, r *http.Request) {
	cameraID := r.PathValue("cameraId")
	if err := validate.CameraID(cameraID); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_camera_id", err.Error())
		return
	}

	var req upsertCameraRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body",
			"body không phải JSON hợp lệ hoặc chứa trường không nhận diện được")
		return
	}

	if req.Code == "" {
		writeError(w, http.StatusBadRequest, "invalid_body", "thiếu trường code")
		return
	}
	// Thông báo lỗi từ validate.StreamURL đã được viết để không lộ credential.
	if err := validate.StreamURL(req.StreamURL, h.allowlist); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_stream_url", err.Error())
		return
	}

	// Camera mới nhận policy continuous/7d ngay trong cùng transaction: không có
	// policy thì reconciler hiểu là "không ghi" và camera im lặng không sinh
	// segment nào.
	cam, created, err := h.repo.Upsert(
		r.Context(), cameraID, req.Code, req.StreamURL, recording.DefaultPolicy())
	if err != nil {
		slog.Error("upsert camera thất bại", "camera_id", cameraID, "err", err)
		writeError(w, http.StatusInternalServerError, "internal", "không lưu được camera")
		return
	}

	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, toCameraResponse(cam))
}

func toCameraResponse(c metadata.Camera) cameraResponse {
	resp := cameraResponse{
		CameraID:  c.ExtID,
		Code:      c.Code,
		State:     string(c.LastState),
		CreatedAt: c.CreatedAt.UTC().Format("2006-01-02T15:04:05.000Z"),
	}
	if c.LastStateAt != nil {
		s := c.LastStateAt.UTC().Format("2006-01-02T15:04:05.000Z")
		resp.StateAt = &s
	}
	// streamUrl KHÔNG được trả về: nó chứa credential camera, và Control Plane
	// vốn đã biết giá trị nó vừa gửi.
	return resp
}
