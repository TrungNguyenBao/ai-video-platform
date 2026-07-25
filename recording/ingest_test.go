package recording

import (
	"errors"
	"testing"
)

func TestResolveKey(t *testing.T) {
	i := &Ingester{storageRoot: "/media"}

	key, extID, err := i.resolveKey("mp_cam-001", "2026-07-25_06-44-10-231678.mp4")
	if err != nil {
		t.Fatalf("lỗi ngoài dự kiến: %v", err)
	}
	if want := "/media/recordings/mp_cam-001/2026-07-25_06-44-10-231678.mp4"; key != want {
		t.Errorf("key = %q, muốn %q", key, want)
	}
	if extID != "cam-001" {
		t.Errorf("cameraExtID = %q, muốn %q", extID, "cam-001")
	}
}

// Tên segment đến từ hook MediaMTX và trở thành đường dẫn đưa cho ffprobe rồi
// cho retention xoá. Mỗi ca dưới đây là một đường thoát ra khỏi kho lưu trữ hoặc
// vào dòng lệnh ffprobe.
func TestResolveKeyRejects(t *testing.T) {
	i := &Ingester{storageRoot: "/media"}

	tests := []struct {
		name     string
		pathName string
		segment  string
	}{
		{"path không do ta quản", "cam-001", "2026-07-25_06-44-10-231678.mp4"},
		{"path chỉ có tiền tố", "mp_", "2026-07-25_06-44-10-231678.mp4"},
		{"ext_id có ký tự lạ", "mp_cam/../x", "2026-07-25_06-44-10-231678.mp4"},
		{"segment traversal", "mp_cam-001", "../../../etc/passwd"},
		{"segment có dấu phân cách", "mp_cam-001", "sub/2026-07-25_06-44-10-231678.mp4"},
		{"segment bắt đầu bằng gạch nối", "mp_cam-001", "-2026-07-25_06-44-10-231678.mp4"},
		{"segment sai đuôi", "mp_cam-001", "2026-07-25_06-44-10-231678.exe"},
		{"segment rỗng", "mp_cam-001", ""},
		{"segment thiếu phần micro giây", "mp_cam-001", "2026-07-25_06-44-10.mp4"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := i.resolveKey(tc.pathName, tc.segment)
			if err == nil {
				t.Fatalf("muốn lỗi, nhận nil")
			}
			if !errors.Is(err, ErrInvalidSegment) {
				t.Errorf("lỗi = %v, muốn bọc ErrInvalidSegment", err)
			}
		})
	}
}

// Segment nền LUÔN là continuous, kể cả khi policy đặt mode event: clip event là
// file riêng cắt ra sau. Ghi 'event' cho segment nền khiến jump-to-event ở P4
// nhảy vào giữa một segment 10 phút.
func TestRecordingTypeFor(t *testing.T) {
	for mode, want := range map[string]string{
		"continuous": "continuous",
		"event":      "continuous",
		"motion":     "motion",
		"schedule":   "schedule",
	} {
		if got := recordingTypeFor(mode); got != want {
			t.Errorf("recordingTypeFor(%q) = %q, muốn %q", mode, got, want)
		}
	}
}
