package storage

import (
	"context"
	"time"
)

// FileInfo là metadata tối thiểu về một file đã lưu.
type FileInfo struct {
	Size    int64
	ModTime time.Time
}

// Backend là lớp trừu tượng lưu trữ.
//
// CỐ TÌNH CHỈ BA METHOD. MVP không cần Put/Open:
//   - MediaMTX ghi segment thẳng xuống đĩa, không đi qua đây
//   - ffprobe/ffmpeg đọc theo đường dẫn, không đi qua đây
//   - ký URL là việc của auth/signed_url.go, không nhân bản ở đây
//
// `Open() io.ReadSeekCloser` đặc biệt là một cái bẫy: nó chính là chữ ký người ta
// cần để stream byte QUA media-api, điều mà ranh giới sản phẩm cấm. Thêm Put/Open
// khi backend đầu tiên không phải local disk xuất hiện, không sớm hơn.
type Backend interface {
	// Path đổi key thành đường dẫn filesystem để đưa cho ffprobe/ffmpeg.
	Path(key string) (string, error)

	// Stat trả về metadata file.
	Stat(ctx context.Context, key string) (FileInfo, error)

	// Delete xoá file. IDEMPOTENT: file không tồn tại trả nil, không phải lỗi.
	//
	// Retention (P6) dựa vào tính chất này: một file đã bị xoá tay trước đó không
	// được biến thành lỗi vĩnh viễn khiến job retry mãi trên cùng một row.
	Delete(ctx context.Context, key string) error
}
