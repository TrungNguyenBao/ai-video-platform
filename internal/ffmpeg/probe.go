package ffmpeg

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// MediaInfo là metadata trích từ một file media.
type MediaInfo struct {
	DurationSec int
	SizeBytes   int64
	Codec       string
	Width       int
	Height      int
	FPS         int
}

// Resolution trả về dạng "1280x720", rỗng nếu thiếu thông tin.
func (m MediaInfo) Resolution() string {
	if m.Width == 0 || m.Height == 0 {
		return ""
	}
	return fmt.Sprintf("%dx%d", m.Width, m.Height)
}

// probeOutput khớp JSON của ffprobe.
type probeOutput struct {
	Format struct {
		Duration string `json:"duration"`
		Size     string `json:"size"`
	} `json:"format"`
	Streams []struct {
		CodecName  string `json:"codec_name"`
		CodecType  string `json:"codec_type"`
		Width      int    `json:"width"`
		Height     int    `json:"height"`
		RFrameRate string `json:"r_frame_rate"` // dạng phân số, vd "25/1"
	} `json:"streams"`
}

// Probe trích metadata của một file media.
//
// path đi sau `--` để một tên file bắt đầu bằng `-` không bị hiểu thành cờ dòng
// lệnh. Đường dẫn ở đây có nguồn gốc từ hook MediaMTX và từ cột DB, nên phải coi
// là dữ liệu ngoài.
func (r *Runner) Probe(ctx context.Context, path string) (MediaInfo, error) {
	out, err := r.run(ctx, r.ffprobeBin,
		"-v", "error",
		"-print_format", "json",
		"-show_format",
		"-show_streams",
		"--", path,
	)
	if err != nil {
		return MediaInfo{}, err
	}

	var p probeOutput
	if err := json.Unmarshal(out, &p); err != nil {
		return MediaInfo{}, fmt.Errorf("giải mã ffprobe: %w", err)
	}

	info := MediaInfo{
		DurationSec: parseDurationSec(p.Format.Duration),
		SizeBytes:   parseInt64(p.Format.Size),
	}
	for _, s := range p.Streams {
		if s.CodecType != "video" {
			continue
		}
		info.Codec = s.CodecName
		info.Width, info.Height = s.Width, s.Height
		info.FPS = parseFrameRate(s.RFrameRate)
		break // chỉ quan tâm stream video đầu tiên
	}
	if info.Codec == "" {
		return MediaInfo{}, fmt.Errorf("file không có stream video: %s", path)
	}
	return info, nil
}

// parseDurationSec đổi "60.000000" thành giây, làm tròn xuống.
func parseDurationSec(s string) int {
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < 0 {
		return 0
	}
	return int(f)
}

func parseInt64(s string) int64 {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// parseFrameRate đổi "25/1" thành 25.
//
// Tồn tại vì MediaMTX KHÔNG expose metric FPS (đo ở spike S7). ffprobe là nguồn
// FPS duy nhất, và P3 vốn đã chạy ffprobe trên mỗi segment — P7 lấy lại từ đây
// chứ không cần sampler riêng.
func parseFrameRate(s string) int {
	num, den, ok := strings.Cut(s, "/")
	if !ok {
		return 0
	}
	n, err1 := strconv.ParseFloat(num, 64)
	d, err2 := strconv.ParseFloat(den, 64)
	if err1 != nil || err2 != nil || d == 0 {
		return 0
	}
	fps := n / d
	if fps < 0 || fps > 1000 { // giá trị vô lý: thà bỏ trống còn hơn ghi số sai
		return 0
	}
	return int(math.Round(fps))
}
