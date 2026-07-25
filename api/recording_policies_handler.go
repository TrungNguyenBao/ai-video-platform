package api

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/ai-retail/ai-video-platform/internal/validate"
	"github.com/ai-retail/ai-video-platform/metadata"
	"github.com/ai-retail/ai-video-platform/recording"
)

// RecordingPoliciesHandler phục vụ PUT /media/recording-policies/{cameraId}.
type RecordingPoliciesHandler struct {
	repo *metadata.RecordingPoliciesRepo
}

// NewRecordingPoliciesHandler tạo handler.
func NewRecordingPoliciesHandler(repo *metadata.RecordingPoliciesRepo) *RecordingPoliciesHandler {
	return &RecordingPoliciesHandler{repo: repo}
}

type putPolicyRequest struct {
	Mode                string `json:"mode"`
	RetentionDays       *int   `json:"retentionDays"`
	CustomRetentionDays *int   `json:"customRetentionDays"`
	StorageType         string `json:"storageType"`
}

type policyResponse struct {
	CameraID string `json:"cameraId"`
	Mode     string `json:"mode"`
	// RetentionDays/CustomRetentionDays trả lại đúng cái đã gửi;
	// EffectiveRetentionDays là con số thật sự dùng để tính expires_at.
	RetentionDays          *int   `json:"retentionDays"`
	CustomRetentionDays    *int   `json:"customRetentionDays"`
	EffectiveRetentionDays int    `json:"effectiveRetentionDays"`
	StorageType            string `json:"storageType"`
	// ActualStorageType là nơi byte THỰC SỰ nằm. Luôn 'local' trong MVP; trả về
	// để Control Plane thấy ngay khoảng cách giữa ý định và thực tế thay vì phải
	// đọc tài liệu mới biết.
	ActualStorageType string `json:"actualStorageType"`
	// RecordingsRecomputed là số recording đã có được tính lại expires_at.
	RecordingsRecomputed int64  `json:"recordingsRecomputed"`
	UpdatedAt            string `json:"updatedAt"`
}

// Put lưu chính sách recording cho một camera.
//
// Handler KHÔNG gọi MediaMTX. Nó ghi ý định vào DB, reconciler hội tụ cờ record
// ở chu kỳ kế tiếp (2s). Cách này chịu được MediaMTX đang restart, và quan trọng
// hơn: path do control API tạo không tồn tại qua lần MediaMTX khởi động lại, nên
// chỉ có vòng đối chiếu mới giữ được recording bật lâu dài.
func (h *RecordingPoliciesHandler) Put(w http.ResponseWriter, r *http.Request) {
	cameraID := r.PathValue("cameraId")
	if err := validate.CameraID(cameraID); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_camera_id", err.Error())
		return
	}

	var req putPolicyRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body",
			"body không phải JSON hợp lệ hoặc chứa trường không nhận diện được")
		return
	}

	policy, effective, err := recording.ValidatePolicy(recording.PolicyInput{
		Mode:                req.Mode,
		RetentionDays:       req.RetentionDays,
		CustomRetentionDays: req.CustomRetentionDays,
		StorageType:         req.StorageType,
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_policy", err.Error())
		return
	}

	saved, recomputed, err := h.repo.Upsert(r.Context(), cameraID, policy, effective)
	switch {
	case errors.Is(err, metadata.ErrNotFound):
		writeError(w, http.StatusNotFound, "camera_not_found",
			"camera chưa được đăng ký: gọi PUT /media/cameras/{cameraId} trước")
		return
	case err != nil:
		slog.Error("lưu recording policy thất bại", "camera_id", cameraID, "err", err)
		writeError(w, http.StatusInternalServerError, "internal", "không lưu được policy")
		return
	}

	recording.WarnStorageMismatch(cameraID, saved.StorageType)
	slog.Info("đã lưu recording policy",
		"camera_id", cameraID, "mode", saved.Mode,
		"effective_retention_days", effective,
		"storage_type_requested", saved.StorageType,
		"recordings_recomputed", recomputed)

	body := policyResponse{
		CameraID:               cameraID,
		Mode:                   saved.Mode,
		RetentionDays:          saved.RetentionDays,
		CustomRetentionDays:    saved.CustomRetentionDays,
		EffectiveRetentionDays: effective,
		StorageType:            saved.StorageType,
		ActualStorageType:      recording.StorageLocal,
		RecordingsRecomputed:   recomputed,
		UpdatedAt:              saved.UpdatedAt.UTC().Format("2006-01-02T15:04:05.000Z"),
	}

	// motion/schedule: policy ĐÃ được lưu (và expires_at đã tính lại) nhưng chế
	// độ chưa chạy. 501 nói đúng điều đó — không phải "yêu cầu sai", cũng không
	// phải "đã bật xong".
	if !recording.Records(saved.Mode) {
		writeJSON(w, http.StatusNotImplemented, errorBody{
			Code: "mode_not_implemented",
			Message: "policy đã được lưu nhưng mode " + saved.Mode +
				" chưa được triển khai trong MVP: camera này sẽ KHÔNG ghi",
			Details: map[string]any{"policy": body},
		})
		return
	}

	writeJSON(w, http.StatusOK, body)
}
