// Package localdisk là backend lưu trữ trên đĩa cục bộ.
//
// "Key" ở đây là đường dẫn trong không gian tên container (vd
// /media/recordings/mp_cam-1/2026-07-25_06-44-10-231678.mp4) — chính giá trị
// nằm trong recordings.file_path. Mọi thao tác filesystem đi qua PathMapper để
// chặn traversal và symlink escape.
package localdisk

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/ai-retail/ai-video-platform/storage"
)

// Backend hiện thực storage.Backend trên filesystem.
type Backend struct {
	mapper *storage.PathMapper
}

// New tạo backend.
func New(m *storage.PathMapper) *Backend { return &Backend{mapper: m} }

var _ storage.Backend = (*Backend)(nil)

// Path đổi key thành đường dẫn host, đã kiểm tra nằm trong storage root.
func (b *Backend) Path(key string) (string, error) {
	return b.mapper.ToHost(key)
}

// Stat trả về kích thước và mtime.
func (b *Backend) Stat(_ context.Context, key string) (storage.FileInfo, error) {
	p, err := b.mapper.ToHost(key)
	if err != nil {
		return storage.FileInfo{}, err
	}
	fi, err := os.Stat(p)
	if err != nil {
		return storage.FileInfo{}, err
	}
	return storage.FileInfo{Size: fi.Size(), ModTime: fi.ModTime().UTC()}, nil
}

// Delete xoá file. File không tồn tại KHÔNG phải lỗi.
//
// Sau khi xoá, thử dọn thư mục cha nếu nó rỗng — cây recordings/<camera>/ sẽ
// tích tụ thư mục rỗng của camera đã ngừng hoạt động nếu không dọn.
func (b *Backend) Delete(_ context.Context, key string) error {
	p, err := b.mapper.ToHost(key)
	if err != nil {
		// Path nằm ngoài root: KHÔNG xoá, và báo lỗi. Đây là lớp chặn cuối cùng
		// giữa một row DB hỏng và việc xoá file ngoài kho lưu trữ.
		return err
	}

	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("xoá %s: %w", key, err)
	}

	// Dọn thư mục rỗng. Lỗi ở đây không quan trọng: file đã xoá xong, và
	// os.Remove trên thư mục còn file sẽ tự thất bại vô hại.
	if dir := filepath.Dir(p); dir != b.mapper.HostRoot() {
		_ = os.Remove(dir)
	}
	return nil
}
