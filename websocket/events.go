// Package websocket phát sự kiện hạ tầng tới Control Plane.
//
// CHỈ sự kiện hạ tầng: stream lên/xuống, recording bắt đầu/kết thúc, export xong,
// snapshot đã tạo. Không có sự kiện nghiệp vụ nào ở đây — đó là ranh giới bất di
// bất dịch của platform này.
package websocket

import "time"

// Tên sự kiện. Danh sách đóng — thêm sự kiện là mở rộng hợp đồng với Control Plane.
const (
	EventStreamOnline      = "stream.online"
	EventStreamOffline     = "stream.offline"
	EventRecordingStarted  = "recording.started"
	EventRecordingFinished = "recording.finished"
	EventExportCompleted   = "export.completed"
	EventSnapshotCreated   = "snapshot.created"
)

// Event là envelope chung cho mọi sự kiện, khớp schema WebSocketEvent trong
// openapi-media.yaml.
type Event struct {
	Event     string         `json:"event"`
	CameraID  string         `json:"cameraId"`
	Timestamp time.Time      `json:"timestamp"`
	Data      map[string]any `json:"data,omitempty"`
}

// NewEvent dựng event với timestamp UTC.
//
// Ép UTC ở đây chứ không tin time.Now(): toàn hệ thống chạy UTC, nhưng một
// timestamp lệch múi giờ lọt tới Control Plane sẽ rất khó lần ra nguồn gốc.
func NewEvent(name, cameraID string, data map[string]any) Event {
	return Event{
		Event:     name,
		CameraID:  cameraID,
		Timestamp: time.Now().UTC(),
		Data:      data,
	}
}
