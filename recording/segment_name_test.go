package recording

import (
	"strings"
	"testing"
	"time"
)

func TestParseSegmentPath(t *testing.T) {
	ref, err := ParseSegmentPath("/media/recordings/mp_cam-1/2026-07-25_06-44-10-231678.mp4")
	if err != nil {
		t.Fatalf("ParseSegmentPath: %v", err)
	}
	if ref.CameraExtID != "cam-1" {
		t.Errorf("CameraExtID = %q, want cam-1", ref.CameraExtID)
	}
	want := time.Date(2026, 7, 25, 6, 44, 10, 231678000, time.UTC)
	if !ref.StartTime.Equal(want) {
		t.Errorf("StartTime = %s, want %s", ref.StartTime, want)
	}
	if ref.StartTime.Location() != time.UTC {
		t.Errorf("StartTime location = %v, phải là UTC", ref.StartTime.Location())
	}
}

func TestParseSegmentPath_AlwaysUTCRegardlessOfLocalZone(t *testing.T) {
	// Đây là bảo vệ chính chống lỗi lệch múi giờ: dù process chạy ở múi nào,
	// tên file vẫn phải đọc ra cùng một thời điểm UTC. Lệch 7h ở đây nghĩa là
	// expires_at lệch 7h và retention xoá sớm 7 tiếng.
	saved := time.Local
	defer func() { time.Local = saved }()
	time.Local = time.FixedZone("ICT", 7*3600)

	ref, err := ParseSegmentPath("/media/recordings/mp_cam-1/2026-07-25_06-44-10-000000.mp4")
	if err != nil {
		t.Fatal(err)
	}
	want := time.Date(2026, 7, 25, 6, 44, 10, 0, time.UTC)
	if !ref.StartTime.Equal(want) {
		t.Errorf("StartTime = %s, want %s — múi giờ local đã ảnh hưởng kết quả",
			ref.StartTime.UTC(), want)
	}
}

func TestParseSegmentPath_RejectsUnmanagedPath(t *testing.T) {
	// Segment nằm ngoài cây do media-api quản (vd path từ file cấu hình MediaMTX).
	for _, key := range []string{
		"/media/recordings/cam-test/2026-07-25_06-44-10-000000.mp4",
		"/media/recordings/2026-07-25_06-44-10-000000.mp4",
	} {
		if _, err := ParseSegmentPath(key); err == nil {
			t.Errorf("ParseSegmentPath(%q) được chấp nhận", key)
		}
	}
}

func TestParseSegmentPath_RejectsBadFilename(t *testing.T) {
	for _, name := range []string{
		"khong-phai-thoi-gian.mp4",
		"2026-07-25_06-44-10.mp4",         // thiếu micro giây
		"2026-13-45_99-99-99-000000.mp4",  // ngày giờ vô lý
		"2026-07-25_06-44-10-9999999.mp4", // micro giây quá lớn
		"2026-07-25_06-44-10-abc.mp4",     // micro giây không phải số
	} {
		if _, err := ParseSegmentPath("/media/recordings/mp_cam-1/" + name); err == nil {
			t.Errorf("tên file %q được chấp nhận", name)
		}
	}
}

func TestVerifyAgainstModTime(t *testing.T) {
	start := time.Date(2026, 7, 25, 6, 44, 10, 0, time.UTC)
	const dur = 60

	// mtime = lúc segment đóng = start + duration.
	if err := VerifyAgainstModTime(start, start.Add(dur*time.Second), dur); err != nil {
		t.Errorf("trường hợp khớp bị từ chối: %v", err)
	}
	// Lệch nhỏ (ghi đệm, làm tròn) vẫn chấp nhận.
	if err := VerifyAgainstModTime(start, start.Add(dur*time.Second+30*time.Second), dur); err != nil {
		t.Errorf("lệch 30s bị từ chối: %v", err)
	}
}

func TestVerifyAgainstModTime_RejectsTimezoneSkew(t *testing.T) {
	// Kịch bản thật: MediaMTX ghi tên file theo giờ ICT còn media-api đọc là UTC.
	// Lệch 7 tiếng. Không chặn ở đây thì expires_at lệch 7h và retention xoá sớm.
	start := time.Date(2026, 7, 25, 6, 44, 10, 0, time.UTC)
	const dur = 60
	mtime := start.Add(dur*time.Second + 7*time.Hour)

	err := VerifyAgainstModTime(start, mtime, dur)
	if err == nil {
		t.Fatal("lệch 7 giờ được chấp nhận")
	}
	if !strings.Contains(err.Error(), "múi giờ") {
		t.Errorf("thông báo lỗi không nêu nguyên nhân khả dĩ nhất: %v", err)
	}
}

func TestVerifyAgainstModTime_SkipsWhenDataInsufficient(t *testing.T) {
	start := time.Date(2026, 7, 25, 6, 44, 10, 0, time.UTC)
	if err := VerifyAgainstModTime(start, time.Time{}, 60); err != nil {
		t.Errorf("mtime rỗng phải bỏ qua kiểm tra, nhận %v", err)
	}
	if err := VerifyAgainstModTime(start, start, 0); err != nil {
		t.Errorf("duration=0 phải bỏ qua kiểm tra, nhận %v", err)
	}
}
