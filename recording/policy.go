package recording

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/ai-retail/ai-video-platform/metadata"
)

// Mode là chế độ recording của một camera.
type Mode string

const (
	ModeContinuous Mode = "continuous"
	ModeEvent      Mode = "event"
	ModeMotion     Mode = "motion"
	ModeSchedule   Mode = "schedule"
)

// StorageLocal là backend duy nhất MVP thực sự ghi tới.
const StorageLocal = "local"

// maxCustomRetentionDays chặn giá trị vô lý.
//
// Không có trần, một số như 36500 sẽ lặng lẽ vô hiệu hoá retention cho camera đó
// — disk đầy sau vài tháng và triệu chứng lại trông giống lỗi của retention job.
const maxCustomRetentionDays = 365

// DefaultPolicy là chính sách gán cho camera vừa đăng ký mà chưa có policy.
//
// Camera không có policy sẽ không ghi gì cả — live chạy bình thường nên triệu
// chứng duy nhất là timeline trống. Mặc định continuous/7 ngày biến trường hợp
// hay gặp nhất thành hành vi mặc định, còn Control Plane vẫn ghi đè được bằng
// PUT /media/recording-policies/{cameraId}.
func DefaultPolicy() metadata.DefaultPolicy {
	return metadata.DefaultPolicy{Mode: string(ModeContinuous), RetentionDays: 7}
}

// PolicyInput là policy do Control Plane gửi, trước khi kiểm tra.
type PolicyInput struct {
	Mode                string
	RetentionDays       *int
	CustomRetentionDays *int
	StorageType         string
}

// Records cho biết mode này có bật ghi liên tục xuống disk hay không.
//
// `event` CÓ ghi liên tục: clip sự kiện được cắt ra từ segment continuous. Bật
// một kết nối RTSP thứ hai để ghi riêng lúc có sự kiện sẽ vi phạm yêu cầu "một
// camera chỉ một kết nối tới gateway", và cũng không lấy được pre-roll — khoảng
// thời gian TRƯỚC sự kiện chỉ tồn tại nếu ta đã ghi sẵn.
func Records(mode string) bool {
	return Mode(mode) == ModeContinuous || Mode(mode) == ModeEvent
}

// ValidatePolicy kiểm tra và chuẩn hoá policy.
//
// Trả về policy đã chuẩn hoá cùng số ngày retention hiệu lực. Lỗi trả về đều là
// lỗi 400 — mô tả đủ để Control Plane sửa mà không phải đọc code.
func ValidatePolicy(in PolicyInput) (metadata.RecordingPolicy, int, error) {
	var zero metadata.RecordingPolicy

	switch Mode(in.Mode) {
	case ModeContinuous, ModeEvent, ModeMotion, ModeSchedule:
	default:
		return zero, 0, fmt.Errorf(
			"mode %q không hợp lệ: phải là continuous, event, motion hoặc schedule", in.Mode)
	}

	if in.RetentionDays != nil {
		switch *in.RetentionDays {
		case 7, 15, 30:
		default:
			return zero, 0, fmt.Errorf(
				"retentionDays phải là 7, 15 hoặc 30 (nhận %d); giá trị khác dùng customRetentionDays",
				*in.RetentionDays)
		}
	}
	if in.CustomRetentionDays != nil {
		if *in.CustomRetentionDays < 1 || *in.CustomRetentionDays > maxCustomRetentionDays {
			return zero, 0, fmt.Errorf("customRetentionDays phải trong khoảng 1..%d (nhận %d)",
				maxCustomRetentionDays, *in.CustomRetentionDays)
		}
	}

	effective, ok := EffectiveRetentionDays(metadata.RecordingPolicy{
		RetentionDays:       in.RetentionDays,
		CustomRetentionDays: in.CustomRetentionDays,
	})
	if !ok {
		return zero, 0, errors.New(
			"phải đặt retentionDays hoặc customRetentionDays: không có hạn lưu trữ thì " +
				"expires_at là NULL và retention không bao giờ dọn được camera này")
	}

	storage := in.StorageType
	if storage == "" {
		storage = StorageLocal
	}
	switch storage {
	case StorageLocal, "nas", "minio", "s3":
	default:
		return zero, 0, fmt.Errorf(
			"storageType %q không hợp lệ: phải là local, nas, minio hoặc s3", storage)
	}

	return metadata.RecordingPolicy{
		Mode:                in.Mode,
		RetentionDays:       in.RetentionDays,
		CustomRetentionDays: in.CustomRetentionDays,
		StorageType:         storage,
	}, effective, nil
}

// EffectiveRetentionDays trả về số ngày THỰC SỰ dùng để tính expires_at.
//
// customRetentionDays thắng khi cả hai cùng có — nó là cái cụ thể hơn. ok=false
// khi không có giá trị nào: khi đó expires_at phải để NULL chứ không được đoán,
// vì đoán sai theo hướng ngắn là xoá dữ liệu sớm.
func EffectiveRetentionDays(p metadata.RecordingPolicy) (int, bool) {
	switch {
	case p.CustomRetentionDays != nil:
		return *p.CustomRetentionDays, true
	case p.RetentionDays != nil:
		return *p.RetentionDays, true
	default:
		return 0, false
	}
}

// WarnStorageMismatch ghi cảnh báo khi ý định lưu trữ khác thực tế.
//
// MVP nhận storageType nas/minio/s3 để không mất thông tin cấu hình, nhưng byte
// vẫn nằm trên local disk. Im lặng ở đây nghĩa là vận hành tin rằng dữ liệu đã ở
// S3 và không backup ổ POC.
//
// Metric storage_type_mismatch thuộc P7 (chưa có package metrics); tới đó thì
// đếm ngay tại đây thay vì thêm chỗ đếm thứ hai.
func WarnStorageMismatch(cameraExtID, requested string) {
	if requested == StorageLocal {
		return
	}
	slog.Warn("storage_type_mismatch: policy yêu cầu backend khác local nhưng MVP "+
		"vẫn ghi xuống local disk — dữ liệu KHÔNG nằm ở nơi Control Plane nghĩ",
		"camera_id", cameraExtID, "requested", requested, "actual", StorageLocal)
}

// RecordStateSource cung cấp cờ record mong muốn cho reconciler.
//
// Handler chỉ ghi ý định vào DB; việc đưa MediaMTX về đúng trạng thái là của
// vòng đối chiếu. Nếu handler tự PATCH, một lần MediaMTX restart (config path do
// API tạo không được lưu xuống file) sẽ khiến path được dựng lại với record=false
// và camera ngừng ghi vĩnh viễn mà không có lỗi nào.
type RecordStateSource struct {
	repo *metadata.RecordingPoliciesRepo
}

// NewRecordStateSource tạo nguồn trạng thái record cho reconciler.
func NewRecordStateSource(repo *metadata.RecordingPoliciesRepo) *RecordStateSource {
	return &RecordStateSource{repo: repo}
}

// RecordEnabledByCamera trả về cờ record mong muốn, khoá theo camera ext_id.
func (s *RecordStateSource) RecordEnabledByCamera(ctx context.Context) (map[string]bool, error) {
	modes, err := s.repo.ModesByCameraExtID(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(modes))
	for extID, mode := range modes {
		out[extID] = Records(mode)
	}
	return out, nil
}
