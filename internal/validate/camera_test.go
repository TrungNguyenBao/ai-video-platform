package validate

import (
	"net"
	"strings"
	"testing"
)

func TestCameraID_Accepts(t *testing.T) {
	for _, id := range []string{"cam-001", "cam_001", "CAM1", "a", strings.Repeat("a", 64)} {
		if err := CameraID(id); err != nil {
			t.Errorf("CameraID(%q) = %v, phải hợp lệ", id, err)
		}
	}
}

func TestCameraID_RejectsTraversalAndReserved(t *testing.T) {
	// ext_id thành tên MediaMTX path rồi thành thư mục ghi recording.
	cases := []string{
		"", "..", "../etc", "cam/001", `cam\001`, "cam%2F001", "cam 001",
		"cam.001", "all", "all_others", "ALL", strings.Repeat("a", 65),
	}
	for _, id := range cases {
		if err := CameraID(id); err == nil {
			t.Errorf("CameraID(%q) được chấp nhận — phải bị từ chối", id)
		}
	}
}

func mustCIDR(t *testing.T, s string) *net.IPNet {
	t.Helper()
	_, n, err := net.ParseCIDR(s)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestStreamURL_RejectsBadScheme(t *testing.T) {
	for _, u := range []string{
		"http://10.0.0.5/stream", "file:///etc/passwd", "ftp://10.0.0.5/x", "10.0.0.5/stream",
	} {
		if err := StreamURL(u, nil); err == nil {
			t.Errorf("StreamURL(%q) được chấp nhận — scheme phải bị từ chối", u)
		}
	}
}

func TestStreamURL_RejectsDangerousIPsEvenWithoutAllowlist(t *testing.T) {
	// Đây là các dải luôn sai với một camera. Allowlist rỗng KHÔNG có nghĩa là
	// cho phép tất cả.
	cases := []string{
		"rtsp://127.0.0.1:554/s",       // loopback
		"rtsp://[::1]:554/s",           // loopback v6
		"rtsp://169.254.169.254/s",     // metadata endpoint cloud
		"rtsp://169.254.1.1/s",         // link-local
		"rtsp://0.0.0.0/s",             // unspecified
		"rtsp://239.255.255.250:554/s", // multicast
	}
	for _, u := range cases {
		if err := StreamURL(u, nil); err == nil {
			t.Errorf("StreamURL(%q) được chấp nhận — phải bị chặn kể cả khi allowlist rỗng", u)
		}
	}
}

func TestStreamURL_RejectsNonCanonicalLoopbackForms(t *testing.T) {
	// net.ParseIP chỉ nhận dotted-quad và IPv6 chuẩn, nhưng resolver của Go và
	// glibc còn nhận IP thập phân và bát phân. Chỉ dựa vào ParseIP thì các dạng
	// dưới đây rơi xuống nhánh hostname và lọt qua.
	cases := []struct{ url, why string }{
		{"rtsp://localhost:554/s", "localhost"},
		{"rtsp://LOCALHOST:554/s", "localhost hoa"},
		{"rtsp://foo.localhost:554/s", "hậu tố .localhost"},
		{"rtsp://2130706433:554/s", "127.0.0.1 dạng thập phân"},
		{"rtsp://0177.0.0.1/s", "127.0.0.1 dạng bát phân"},
		{"rtsp://2852039166/s", "169.254.169.254 dạng thập phân"},
	}
	for _, c := range cases {
		if err := StreamURL(c.url, nil); err == nil {
			t.Errorf("StreamURL(%q) được chấp nhận — %s", c.url, c.why)
		}
	}
}

func TestStreamURL_StillAcceptsRealHostnames(t *testing.T) {
	// Siết quá tay sẽ chặn cả camera đặt tên bằng DNS thật.
	for _, u := range []string{
		"rtsp://camera-01.lan:554/s",
		"rtsp://cam.factory.internal/stream1",
		"rtsp://nvr1:554/ch01",
	} {
		if err := StreamURL(u, nil); err != nil {
			t.Errorf("StreamURL(%q) bị từ chối: %v", u, err)
		}
	}
}

func TestStreamURL_EnforcesAllowlist(t *testing.T) {
	allow := []*net.IPNet{mustCIDR(t, "10.0.0.0/8"), mustCIDR(t, "192.168.1.0/24")}

	if err := StreamURL("rtsp://user:pass@10.5.5.5:554/stream1", allow); err != nil {
		t.Errorf("IP trong allowlist bị từ chối: %v", err)
	}
	if err := StreamURL("rtsp://192.168.1.50:554/s", allow); err != nil {
		t.Errorf("IP trong allowlist bị từ chối: %v", err)
	}
	if err := StreamURL("rtsp://8.8.8.8:554/s", allow); err == nil {
		t.Error("IP ngoài allowlist được chấp nhận")
	}
	if err := StreamURL("rtsp://192.168.2.50:554/s", allow); err == nil {
		t.Error("IP ngoài allowlist (sát dải) được chấp nhận")
	}
}

func TestStreamURL_HostnameRejectedWhenAllowlistActive(t *testing.T) {
	// Resolve DNS lúc validate rồi kết nối lúc khác là cửa sổ TOCTOU. Khi allowlist
	// bật, chỉ nhận IP literal để lời hứa giới hạn dải mạng là thật.
	allow := []*net.IPNet{mustCIDR(t, "10.0.0.0/8")}
	if err := StreamURL("rtsp://camera.local:554/s", allow); err == nil {
		t.Error("hostname được chấp nhận trong khi allowlist đang bật")
	}
	// Không có allowlist thì hostname là hợp lệ.
	if err := StreamURL("rtsp://camera.local:554/s", nil); err != nil {
		t.Errorf("hostname bị từ chối dù không có allowlist: %v", err)
	}
}

func TestStreamURL_ErrorNeverLeaksCredential(t *testing.T) {
	// Thông báo lỗi có thể tới tay client hoặc vào log.
	err := StreamURL("rtsp://admin:s3cret@127.0.0.1:554/s", nil)
	if err == nil {
		t.Fatal("loopback phải bị từ chối")
	}
	if strings.Contains(err.Error(), "s3cret") {
		t.Errorf("thông báo lỗi lộ password: %v", err)
	}

	err = StreamURL("://admin:s3cret@bad", nil)
	if err != nil && strings.Contains(err.Error(), "s3cret") {
		t.Errorf("thông báo lỗi parse lộ password: %v", err)
	}
}
