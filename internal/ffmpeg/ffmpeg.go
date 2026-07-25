// Package ffmpeg chạy ffmpeg và ffprobe với timeout bắt buộc.
//
// Timeout không phải tuỳ chọn: ffmpeg đọc một nguồn RTSP chết hoặc một file hỏng
// có thể treo vô hạn. Một tiến trình treo giữ file descriptor, giữ slot worker,
// và với 6 camera thì vài lần treo là đủ làm đứng cả recording lẫn export.
//
// Mọi hàm ở đây dùng exec.CommandContext — không có đường nào spawn tiến trình
// không có deadline.
package ffmpeg

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// Runner chạy ffmpeg/ffprobe.
type Runner struct {
	ffmpegBin  string
	ffprobeBin string
	timeout    time.Duration
}

// NewRunner tạo runner. timeout áp cho MỌI lần chạy.
func NewRunner(timeout time.Duration) *Runner {
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	return &Runner{ffmpegBin: "ffmpeg", ffprobeBin: "ffprobe", timeout: timeout}
}

// Verify xác nhận cả hai binary tồn tại. Gọi lúc khởi động — thiếu ffprobe mà chỉ
// phát hiện khi segment đầu tiên đóng nghĩa là mất dữ liệu trong khoảng đó.
func (r *Runner) Verify() error {
	for _, bin := range []string{r.ffmpegBin, r.ffprobeBin} {
		if _, err := exec.LookPath(bin); err != nil {
			return fmt.Errorf("không tìm thấy %s trong PATH: %w", bin, err)
		}
	}
	return nil
}

// ErrTimeout trả về khi tiến trình bị giết vì quá hạn.
var ErrTimeout = errors.New("tiến trình quá thời gian cho phép")

// run thực thi một lệnh với deadline và trả stdout.
func (r *Runner) run(ctx context.Context, bin string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, bin, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	if ctx.Err() != nil {
		return nil, fmt.Errorf("%w: %s sau %s", ErrTimeout, bin, r.timeout)
	}
	if err != nil {
		// stderr của ffmpeg dài; cắt bớt để log không bị ngập.
		msg := strings.TrimSpace(stderr.String())
		if len(msg) > 512 {
			msg = msg[len(msg)-512:]
		}
		return nil, fmt.Errorf("%s thất bại: %w: %s", bin, err, msg)
	}
	return stdout.Bytes(), nil
}
