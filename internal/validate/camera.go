// Package validate kiểm tra dữ liệu do Control Plane cung cấp trước khi nó chạm
// tới MediaMTX hoặc filesystem.
//
// Hai giá trị ở đây nguy hiểm hơn vẻ ngoài:
//
//	ext_id     → thành tên MediaMTX path → thành thư mục ghi recording
//	stream_url → thành nguồn RTSP MediaMTX chủ động kết nối tới
//
// Cái đầu là đường traversal, cái sau là đường SSRF vào mạng nội bộ.
package validate

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strings"
)

// extIDPattern giới hạn ext_id ở tập ký tự an toàn cho cả tên path MediaMTX lẫn
// tên thư mục trên mọi hệ điều hành.
var extIDPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

// reservedPathNames là tên có ngữ nghĩa đặc biệt trong MediaMTX.
// Dùng chúng làm tên camera sẽ ảnh hưởng tới các path khác.
var reservedPathNames = map[string]bool{
	"all":        true,
	"all_others": true,
}

// allowedStreamSchemes là các scheme MediaMTX được phép kết nối tới.
// Cố tình hẹp: MediaMTX hỗ trợ nhiều scheme hơn, nhưng MVP chỉ ingest RTSP.
var allowedStreamSchemes = map[string]bool{
	"rtsp":  true,
	"rtsps": true,
}

// CameraID kiểm tra ext_id dùng được làm tên MediaMTX path và tên thư mục.
func CameraID(id string) error {
	if id == "" {
		return errors.New("cameraId rỗng")
	}
	if !extIDPattern.MatchString(id) {
		return fmt.Errorf("cameraId %q không hợp lệ: chỉ cho phép chữ, số, gạch dưới, "+
			"gạch nối, tối đa 64 ký tự", id)
	}
	if reservedPathNames[strings.ToLower(id)] {
		return fmt.Errorf("cameraId %q là tên dành riêng của MediaMTX", id)
	}
	return nil
}

// StreamURL kiểm tra URL nguồn RTSP.
//
// allowlist rỗng nghĩa là không giới hạn theo dải mạng — nhưng loopback,
// link-local (gồm endpoint metadata 169.254.169.254), unspecified và multicast
// LUÔN bị chặn, kể cả khi allowlist rỗng.
func StreamURL(raw string, allowlist []*net.IPNet) error {
	if strings.TrimSpace(raw) == "" {
		return errors.New("streamUrl rỗng")
	}
	u, err := url.Parse(raw)
	if err != nil {
		// Không đưa raw vào thông báo: nó có thể chứa credential.
		return errors.New("streamUrl không parse được thành URL")
	}
	if !allowedStreamSchemes[strings.ToLower(u.Scheme)] {
		return fmt.Errorf("streamUrl dùng scheme %q, chỉ cho phép rtsp hoặc rtsps", u.Scheme)
	}

	host := u.Hostname()
	if host == "" {
		return errors.New("streamUrl thiếu host")
	}

	ip := net.ParseIP(host)
	if ip == nil {
		// Hostname: không resolve DNS ở đây. Resolve lúc validate rồi kết nối lúc
		// khác là một cửa sổ TOCTOU, và kết quả DNS có thể khác giữa media-api với
		// MediaMTX. Khi có allowlist, chỉ chấp nhận IP literal để lời hứa "chỉ kết
		// nối vào dải này" là thật chứ không phải gần đúng.
		if len(allowlist) > 0 {
			return fmt.Errorf("streamUrl dùng hostname %q nhưng CAMERA_HOST_ALLOWLIST "+
				"đang bật: hãy dùng địa chỉ IP để allowlist kiểm tra được", host)
		}
		return nil
	}

	if err := rejectDangerousIP(ip); err != nil {
		return err
	}
	if len(allowlist) == 0 {
		return nil
	}
	for _, n := range allowlist {
		if n.Contains(ip) {
			return nil
		}
	}
	return fmt.Errorf("streamUrl trỏ tới %s, ngoài CAMERA_HOST_ALLOWLIST", ip)
}

// rejectDangerousIP chặn các dải luôn sai với một camera, kể cả khi allowlist rỗng.
func rejectDangerousIP(ip net.IP) error {
	switch {
	case ip.IsLoopback():
		return fmt.Errorf("streamUrl trỏ tới loopback (%s): camera không nằm trên chính máy này", ip)
	case ip.IsLinkLocalUnicast(), ip.IsLinkLocalMulticast():
		// Bao gồm 169.254.169.254 — endpoint metadata của cloud.
		return fmt.Errorf("streamUrl trỏ tới địa chỉ link-local (%s)", ip)
	case ip.IsUnspecified():
		return fmt.Errorf("streamUrl trỏ tới địa chỉ unspecified (%s)", ip)
	case ip.IsMulticast():
		return fmt.Errorf("streamUrl trỏ tới địa chỉ multicast (%s)", ip)
	}
	return nil
}
