// Package storage cung cấp lớp trừu tượng lưu trữ và ánh xạ đường dẫn
// giữa container MediaMTX và host chạy media-api.
package storage

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"syscall"
)

// PathMapper dịch đường dẫn giữa hai không gian tên:
//
//	container (MediaMTX ghi):  /recordings/cam-001/2026-07-25_08-00-00.mp4
//	host      (media-api đọc): D:\media\storage\cam-001\2026-07-25_08-00-00.mp4
//
// Tồn tại vì media-api chạy native trên host còn MediaMTX chạy trong container.
// Thiếu lớp này thì ffprobe không mở được file, hoặc tệ hơn: kiểm tra traversal
// từ chối mọi segment hợp lệ và người ta nới nó ra cho "chạy được".
//
// PathMapper cũng là ranh giới bảo mật: MỌI đường dẫn có nguồn gốc bên ngoài
// (hook MediaMTX, cột DB) phải đi qua ToHost trước khi chạm filesystem.
type PathMapper struct {
	hostRoot      string // tuyệt đối, đã làm sạch, đã resolve symlink
	containerRoot string // tuyệt đối kiểu Unix, không có dấu / cuối
}

// ErrOutsideRoot trả về khi đường dẫn nằm ngoài storage root sau khi resolve.
var ErrOutsideRoot = errors.New("đường dẫn nằm ngoài storage root")

// NewPathMapper dựng mapper. hostRoot phải tồn tại — nếu không, mọi kiểm tra
// prefix về sau đều dựa trên một gốc không xác định.
func NewPathMapper(hostRoot, containerRoot string) (*PathMapper, error) {
	abs, err := filepath.Abs(hostRoot)
	if err != nil {
		return nil, fmt.Errorf("host root %q: %w", hostRoot, err)
	}
	// Resolve symlink ngay từ gốc: nếu STORAGE_ROOT tự nó là symlink, mọi so sánh
	// prefix về sau sẽ sai nếu không chuẩn hoá ở đây.
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, fmt.Errorf("host root %q không resolve được (tồn tại chưa?): %w", abs, err)
	}
	if !strings.HasPrefix(containerRoot, "/") {
		return nil, fmt.Errorf("container root phải tuyệt đối kiểu Unix, nhận %q", containerRoot)
	}
	if path.Clean(containerRoot) == "/" {
		return nil, errors.New(`container root không được là "/": mọi đường dẫn tuyệt đối ` +
			`sẽ được coi là nằm trong kho lưu trữ`)
	}
	return &PathMapper{
		hostRoot:      filepath.Clean(resolved),
		containerRoot: strings.TrimSuffix(path.Clean(containerRoot), "/"),
	}, nil
}

// HostRoot trả về gốc lưu trữ trên host đã chuẩn hoá.
func (m *PathMapper) HostRoot() string { return m.hostRoot }

// ContainerRoot trả về gốc lưu trữ trong container đã chuẩn hoá.
func (m *PathMapper) ContainerRoot() string { return m.containerRoot }

// ToHost dịch đường dẫn container thành đường dẫn host và xác minh nó nằm
// trong storage root.
//
// Xác minh chạy trên tổ tiên tồn tại sâu nhất, nên hàm vẫn dùng được cho file
// đã bị xoá (retention idempotent cần điều này) mà không mất khả năng chống
// symlink thoát ra ngoài.
func (m *PathMapper) ToHost(containerPath string) (string, error) {
	if containerPath == "" {
		return "", errors.New("đường dẫn rỗng")
	}
	// Byte NUL khiến syscall trả "invalid argument" — một lỗi không phân loại được
	// mà caller sẽ không nhận ra là vấn đề bảo mật. Chặn tường minh.
	if strings.ContainsRune(containerPath, 0) {
		return "", fmt.Errorf("%w: đường dẫn chứa byte NUL", ErrOutsideRoot)
	}
	// Đường dẫn từ MediaMTX luôn kiểu Unix. Clean xử lý ".." trước khi ta so prefix.
	cleaned := path.Clean(containerPath)
	if !strings.HasPrefix(cleaned, "/") {
		return "", fmt.Errorf("%w: %q không tuyệt đối", ErrOutsideRoot, containerPath)
	}
	rel, ok := underRoot(cleaned, m.containerRoot)
	if !ok {
		return "", fmt.Errorf("%w: %q không nằm dưới %q", ErrOutsideRoot, cleaned, m.containerRoot)
	}
	// Đường dẫn trỏ vào CHÍNH gốc lưu trữ phải bị từ chối, không được trả về gốc.
	// `recordings.file_path` là TEXT không ràng buộc định dạng; một row hỏng chứa
	// "/recordings" sẽ khiến retention ở P6 xoá toàn bộ kho của cả 6 camera.
	// Path hợp lệ luôn đặt tên cho một thứ nằm THỰC SỰ bên dưới gốc.
	if rel == "" || rel == "." {
		return "", fmt.Errorf("%w: %q chính là gốc lưu trữ, không phải một file trong đó",
			ErrOutsideRoot, containerPath)
	}
	hostPath := filepath.Join(m.hostRoot, filepath.FromSlash(rel))
	if err := m.verifyWithinRoot(hostPath); err != nil {
		return "", err
	}
	return hostPath, nil
}

// ToContainer dịch đường dẫn host thành đường dẫn container.
// Dùng khi cần cấu hình MediaMTX từ một đường dẫn phía host.
func (m *PathMapper) ToContainer(hostPath string) (string, error) {
	abs, err := filepath.Abs(hostPath)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(m.hostRoot, filepath.Clean(abs))
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: %q không nằm dưới %q", ErrOutsideRoot, abs, m.hostRoot)
	}
	if rel == "." {
		return m.containerRoot, nil
	}
	return m.containerRoot + "/" + filepath.ToSlash(rel), nil
}

// verifyWithinRoot resolve symlink trên tổ tiên tồn tại sâu nhất rồi kiểm tra
// kết quả vẫn nằm trong hostRoot.
//
// Chỉ Clean chuỗi là không đủ: một symlink nằm giữa đường dẫn có thể trỏ ra
// ngoài root mà chuỗi vẫn trông vô hại.
func (m *PathMapper) verifyWithinRoot(hostPath string) error {
	cur := filepath.Clean(hostPath)
	var suffix []string

	for {
		resolved, err := filepath.EvalSymlinks(cur)
		if err == nil {
			full := resolved
			for i := len(suffix) - 1; i >= 0; i-- {
				full = filepath.Join(full, suffix[i])
			}
			if !isWithin(full, m.hostRoot) {
				return fmt.Errorf("%w: %q resolve ra %q", ErrOutsideRoot, hostPath, full)
			}
			return nil
		}
		// ENOTDIR cũng phải tiếp tục đi lên: "/recordings/seg.mp4/con.mp4" xảy ra khi
		// một row cũ trỏ tới đường dẫn mà tổ tiên nay đã là file. P6 retention phải
		// idempotent — coi đây là lỗi cứng sẽ khiến nó retry mãi mãi trên row đó.
		if !os.IsNotExist(err) && !errors.Is(err, syscall.ENOTDIR) {
			return fmt.Errorf("resolve %q: %w", cur, err)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			// Đã lên tới gốc ổ đĩa mà không thấy tổ tiên nào tồn tại.
			return fmt.Errorf("%w: không tổ tiên nào của %q tồn tại", ErrOutsideRoot, hostPath)
		}
		suffix = append(suffix, filepath.Base(cur))
		cur = parent
	}
}

// isWithin báo p có nằm trong (hoặc bằng) root không, so sánh theo thành phần
// đường dẫn chứ không theo tiền tố chuỗi ("/data/media-x" KHÔNG nằm trong "/data/media").
func isWithin(p, root string) bool {
	rel, err := filepath.Rel(root, filepath.Clean(p))
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// underRoot trả về phần đường dẫn tương đối của p so với root (kiểu Unix).
func underRoot(p, root string) (string, bool) {
	if p == root {
		return "", true
	}
	if !strings.HasPrefix(p, root+"/") {
		return "", false
	}
	return strings.TrimPrefix(p, root+"/"), true
}
