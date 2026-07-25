package api

import (
	"encoding/json"
	"log/slog"
	"net/http"
)

// errorBody khớp schema `Error` trong openapi-media.yaml.
type errorBody struct {
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Details map[string]any `json:"details,omitempty"`
}

// writeError trả lỗi theo đúng taxonomy đã khai trong contract.
//
// `code` là mã ổn định để Control Plane phân nhánh; `message` dành cho người đọc.
// Không bao giờ đưa nội dung nhạy cảm (token, credential trong stream_url) vào
// đây — body lỗi là một trong ba đích rò rỉ mà package redact tồn tại để chặn.
func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, errorBody{Code: code, Message: message})
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if body == nil {
		return
	}
	if err := json.NewEncoder(w).Encode(body); err != nil {
		// Header đã gửi, không sửa được status nữa — chỉ ghi nhận.
		slog.Error("ghi response JSON thất bại", "err", err)
	}
}
