// Package recording sinh và quản lý metadata của segment recording.
package recording

import (
	"fmt"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/ai-retail/ai-video-platform/gateway"
)

// segmentLayout khớp phần %Y-%m-%d_%H-%M-%S của recordPath trong mediamtx.yml.
// Phần %f (micro giây) tách riêng vì Go không có verb cho nó sau dấu gạch nối.
const segmentLayout = "2006-01-02_15-04-05"

// maxClockSkew là sai lệch cho phép giữa thời gian trong TÊN FILE và thời gian
// suy ra từ mtime.
//
// Vượt ngưỡng nghĩa là tên file và thực tế không khớp — gần như luôn là lệch múi
// giờ giữa container MediaMTX và service này. Hậu quả nếu bỏ qua: expires_at sai
// theo đúng độ lệch đó, và retention xoá sớm vài tiếng. Mất dữ liệu không hồi
// phục, nên thà từ chối ingest còn hơn ghi một con số sai.
const maxClockSkew = 60 * time.Second

// SegmentRef là một segment đã được phân tích từ đường dẫn.
type SegmentRef struct {
	Key         string    // đường dẫn đầy đủ trong không gian tên container
	CameraExtID string    // ext_id suy từ tên MediaMTX path
	StartTime   time.Time // UTC, lấy từ TÊN FILE
}

// ParseSegmentPath tách camera và thời điểm bắt đầu từ đường dẫn segment.
//
// Đây LÀ nguồn của recordings.start_time. Trước khi có hàm này, kế hoạch nói
// "expires_at = start_time + retentionDays" mà không nói start_time từ đâu:
// ffprobe cho duration/codec/fps, os.Stat cho size — không cái nào cho thời điểm
// bắt đầu.
//
// Thời gian LUÔN đọc là UTC. MediaMTX chạy TZ=UTC (docker-compose.yml), service
// này ép time.Local=UTC lúc khởi động, và Postgres cũng UTC. Parse ở múi giờ
// khác sẽ làm lệch expires_at đúng bằng độ lệch múi giờ.
func ParseSegmentPath(key string) (SegmentRef, error) {
	dir, file := path.Split(path.Clean(key))
	pathName := path.Base(strings.TrimSuffix(dir, "/"))

	extID, ok := gateway.ExtIDFromPath(pathName)
	if !ok {
		return SegmentRef{}, fmt.Errorf(
			"segment %q không nằm trong thư mục do media-api quản (thiếu tiền tố)", key)
	}

	start, err := parseSegmentTime(file)
	if err != nil {
		return SegmentRef{}, fmt.Errorf("segment %q: %w", key, err)
	}
	return SegmentRef{Key: key, CameraExtID: extID, StartTime: start}, nil
}

// parseSegmentTime đọc "2026-07-25_06-44-10-231678.mp4" thành thời điểm UTC.
func parseSegmentTime(file string) (time.Time, error) {
	name := strings.TrimSuffix(file, path.Ext(file))

	// Tách %f: phần sau dấu gạch nối cuối cùng.
	idx := strings.LastIndex(name, "-")
	if idx < 0 {
		return time.Time{}, fmt.Errorf("tên file %q không đúng khuôn %s-<micro>", file, segmentLayout)
	}
	stamp, micro := name[:idx], name[idx+1:]

	t, err := time.ParseInLocation(segmentLayout, stamp, time.UTC)
	if err != nil {
		return time.Time{}, fmt.Errorf("tên file %q không parse được: %w", file, err)
	}
	us, err := strconv.Atoi(micro)
	if err != nil || us < 0 || us > 999999 {
		return time.Time{}, fmt.Errorf("tên file %q có phần micro giây không hợp lệ: %q", file, micro)
	}
	return t.Add(time.Duration(us) * time.Microsecond), nil
}

// VerifyAgainstModTime đối chiếu thời gian trong tên file với mtime của file.
//
// mtime là lúc segment ĐÓNG, nên `mtime - duration` xấp xỉ lúc nó MỞ. Lệch quá
// maxClockSkew nghĩa là tên file không phản ánh thời gian thật — chặn ở đây thay
// vì để retention phát hiện bằng cách xoá nhầm.
func VerifyAgainstModTime(start time.Time, modTime time.Time, durationSec int) error {
	if durationSec <= 0 || modTime.IsZero() {
		return nil // chưa đủ dữ liệu để đối chiếu; không phải lỗi
	}
	derived := modTime.Add(-time.Duration(durationSec) * time.Second)
	skew := start.Sub(derived)
	if skew < 0 {
		skew = -skew
	}
	if skew > maxClockSkew {
		return fmt.Errorf(
			"thời gian trong tên file (%s) lệch %s so với suy ra từ mtime (%s): "+
				"nhiều khả năng lệch múi giờ giữa MediaMTX và media-api — từ chối ingest "+
				"vì expires_at sai sẽ khiến retention xoá sớm",
			start.Format(time.RFC3339), skew.Round(time.Second), derived.Format(time.RFC3339))
	}
	return nil
}
