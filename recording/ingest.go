package recording

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ai-retail/ai-video-platform/gateway"
	"github.com/ai-retail/ai-video-platform/internal/ffmpeg"
	"github.com/ai-retail/ai-video-platform/internal/validate"
	"github.com/ai-retail/ai-video-platform/metadata"
	"github.com/ai-retail/ai-video-platform/storage"
	"github.com/ai-retail/ai-video-platform/websocket"
)

// recordingsSubdir là nhánh của volume media nơi MediaMTX ghi segment.
// Khớp recordPath trong deploy/mediamtx.yml: /media/recordings/%path/...
const recordingsSubdir = "recordings"

// segmentNamePattern là khuôn tên file MediaMTX sinh ra theo recordPath.
//
// Kiểm tra bằng allowlist chứ không phải blocklist. Tên segment đến từ hook
// MediaMTX — dữ liệu ngoài — và nó trở thành một phần đường dẫn filesystem đưa
// cho ffprobe rồi cho retention xoá. Khuôn chặt này loại luôn `..`, dấu phân
// cách thư mục, tên bắt đầu bằng `-` (bị ffprobe hiểu thành cờ dòng lệnh), và
// byte NUL — không cần liệt kê từng thứ một.
var segmentNamePattern = regexp.MustCompile(
	`^[0-9]{4}-[0-9]{2}-[0-9]{2}_[0-9]{2}-[0-9]{2}-[0-9]{2}-[0-9]{1,6}\.(mp4|ts)$`)

// ErrInvalidSegment trả về khi pathName/segmentName không đúng khuôn.
var ErrInvalidSegment = errors.New("tên segment không hợp lệ")

// IngestStats là bộ đếm cho metrics (P7) và chẩn đoán.
type IngestStats struct {
	Inserted  atomic.Int64
	Updated   atomic.Int64
	Unchanged atomic.Int64
	Rejected  atomic.Int64 // tên sai, file thiếu, ffprobe hỏng, lệch đồng hồ
}

// Ingester biến một segment trên đĩa thành một row metadata.
type Ingester struct {
	backend  storage.Backend
	probe    *ffmpeg.Runner
	recs     *metadata.RecordingsRepo
	policies *metadata.RecordingPoliciesRepo
	emit     gateway.EventFunc

	// storageRoot là gốc lưu trữ trong không gian tên container (STORAGE_CONTAINER_ROOT).
	storageRoot string

	Stats IngestStats
}

// NewIngester tạo ingester.
func NewIngester(
	b storage.Backend, probe *ffmpeg.Runner,
	recs *metadata.RecordingsRepo, policies *metadata.RecordingPoliciesRepo,
	emit gateway.EventFunc, storageRoot string,
) *Ingester {
	return &Ingester{
		backend: b, probe: probe, recs: recs, policies: policies,
		emit: emit, storageRoot: strings.TrimSuffix(storageRoot, "/"),
	}
}

// Result mô tả kết quả một lần ingest.
type Result struct {
	RecordingID string
	Key         string
	CameraExtID string
	Outcome     metadata.UpsertOutcome
	Info        ffmpeg.MediaInfo
	StartTime   time.Time
	ExpiresAt   *time.Time
}

// IngestSegment đọc metadata thật của một segment và ghi vào DB.
//
// KHÔNG nhận đường dẫn đầy đủ. Nhận `pathName` (tên MediaMTX path) và
// `segmentName`, rồi tự dựng đường dẫn từ storage root. Endpoint nhận path tuỳ ý
// kết hợp với retention của P6 (`storage.Delete(file_path)`) là một arbitrary
// file delete: post một path bất kỳ → row được tạo → retention xoá file đó → và
// vì "không tồn tại = nil" nên ghi nhận THÀNH CÔNG, không alert.
//
// confirmed=true khi nguồn gọi biết chắc file đã đóng (hook segment-complete).
// Nguồn quan sát từ ngoài (watcher, reconcile) truyền false: số đo trên file
// đang ghi sẽ được sửa ở lần ingest sau.
func (i *Ingester) IngestSegment(ctx context.Context, pathName, segmentName string, confirmed bool) (Result, error) {
	key, extID, err := i.resolveKey(pathName, segmentName)
	if err != nil {
		i.Stats.Rejected.Add(1)
		return Result{}, err
	}

	// Stat trước ffprobe: file thiếu là trường hợp thường gặp (reconcile chạy sau
	// khi retention đã xoá), và nó rẻ hơn nhiều so với spawn một tiến trình.
	fi, err := i.backend.Stat(ctx, key)
	if err != nil {
		i.Stats.Rejected.Add(1)
		return Result{}, fmt.Errorf("đọc thông tin segment %q: %w", key, err)
	}

	hostPath, err := i.backend.Path(key)
	if err != nil {
		i.Stats.Rejected.Add(1)
		return Result{}, err
	}
	info, err := i.probe.Probe(ctx, hostPath)
	if err != nil {
		i.Stats.Rejected.Add(1)
		return Result{}, fmt.Errorf("ffprobe segment %q: %w", key, err)
	}
	// ffprobe đọc size từ header container; os.Stat là số thật trên đĩa và là cái
	// retention dùng để tính dung lượng giải phóng được.
	if fi.Size > 0 {
		info.SizeBytes = fi.Size
	}

	ref, err := ParseSegmentPath(key)
	if err != nil {
		i.Stats.Rejected.Add(1)
		return Result{}, err
	}
	if err := VerifyAgainstModTime(ref.StartTime, fi.ModTime, info.DurationSec); err != nil {
		i.Stats.Rejected.Add(1)
		return Result{}, fmt.Errorf("segment %q: %w", key, err)
	}

	expiresAt, recordingType := i.retention(ctx, extID, ref.StartTime)

	state := metadata.MetadataProvisional
	if confirmed {
		state = metadata.MetadataConfirmed
	}

	rec := metadata.Recording{
		CameraExtID:   extID,
		FilePath:      key,
		StartTime:     ref.StartTime,
		EndTime:       ref.StartTime.Add(time.Duration(info.DurationSec) * time.Second),
		DurationSec:   info.DurationSec,
		FileSize:      info.SizeBytes,
		Codec:         info.Codec,
		Resolution:    info.Resolution(),
		FPS:           info.FPS,
		RecordingType: recordingType,
		// THỰC TẾ, không phải ý định. Policy có thể ghi 's3'; byte vẫn nằm ở đây.
		StorageType:   StorageLocal,
		ExpiresAt:     expiresAt,
		MetadataState: state,
	}

	id, outcome, err := i.recs.Upsert(ctx, rec)
	if err != nil {
		i.Stats.Rejected.Add(1)
		return Result{}, fmt.Errorf("ghi metadata segment %q: %w", key, err)
	}

	switch outcome {
	case metadata.OutcomeInserted:
		i.Stats.Inserted.Add(1)
	case metadata.OutcomeUpdated:
		i.Stats.Updated.Add(1)
	default:
		i.Stats.Unchanged.Add(1)
	}

	res := Result{
		RecordingID: id, Key: key, CameraExtID: extID, Outcome: outcome,
		Info: info, StartTime: ref.StartTime, ExpiresAt: expiresAt,
	}

	// Chỉ phát khi segment thực sự đã đóng VÀ row vừa đổi. Phát ở trạng thái
	// provisional là báo "recording đã xong" cho một file có thể còn đang lớn lên.
	if confirmed && outcome != metadata.OutcomeUnchanged && i.emit != nil {
		i.emit(websocket.EventRecordingFinished, extID, map[string]any{
			"recordingId": id,
			"startTime":   ref.StartTime.Format(time.RFC3339),
			"duration":    info.DurationSec,
			"fileSize":    info.SizeBytes,
		})
	}

	slog.Info("đã ingest segment",
		"camera_id", extID, "key", key, "outcome", outcome,
		"duration_sec", info.DurationSec, "size_bytes", info.SizeBytes,
		"metadata_state", state)
	return res, nil
}

// resolveKey dựng key lưu trữ từ tên path và tên segment, sau khi kiểm tra cả hai.
func (i *Ingester) resolveKey(pathName, segmentName string) (key, cameraExtID string, err error) {
	extID, ok := gateway.ExtIDFromPath(pathName)
	if !ok {
		return "", "", fmt.Errorf("%w: path %q không do media-api quản", ErrInvalidSegment, pathName)
	}
	// Cùng luật với lúc đăng ký camera: ext_id đã thành tên thư mục, nên nó phải
	// vượt qua đúng bộ lọc đã dùng để tạo thư mục đó.
	if err := validate.CameraID(extID); err != nil {
		return "", "", fmt.Errorf("%w: %v", ErrInvalidSegment, err)
	}
	if !segmentNamePattern.MatchString(segmentName) {
		return "", "", fmt.Errorf("%w: %q không đúng khuôn tên segment", ErrInvalidSegment, segmentName)
	}
	return i.storageRoot + "/" + recordingsSubdir + "/" + pathName + "/" + segmentName, extID, nil
}

// retention tính expires_at và recording_type từ policy hiện hành.
//
// Không có policy → expires_at NULL. Đoán một giá trị mặc định ở đây là đoán
// theo hướng có thể xoá sớm; P6 gán expires_at cho row NULL từ policy lúc đó.
func (i *Ingester) retention(ctx context.Context, extID string, start time.Time) (*time.Time, string) {
	p, err := i.policies.Get(ctx, extID)
	if errors.Is(err, metadata.ErrNotFound) {
		slog.Warn("segment không có recording policy: expires_at để NULL, retention sẽ gán sau",
			"camera_id", extID)
		return nil, string(ModeContinuous)
	}
	if err != nil {
		slog.Error("đọc policy khi ingest thất bại: expires_at để NULL",
			"camera_id", extID, "err", err)
		return nil, string(ModeContinuous)
	}

	days, ok := EffectiveRetentionDays(p)
	if !ok {
		return nil, recordingTypeFor(p.Mode)
	}
	exp := start.AddDate(0, 0, days).UTC()
	return &exp, recordingTypeFor(p.Mode)
}

// recordingTypeFor ánh xạ mode của policy sang recording_type của segment liên tục.
//
// Segment do MediaMTX ghi LUÔN là continuous, kể cả khi policy đặt mode `event`:
// clip event là file riêng được cắt ra sau. Ghi 'event' cho segment nền sẽ khiến
// jump-to-event ở P4 nhảy vào giữa một segment 10 phút.
func recordingTypeFor(mode string) string {
	if Mode(mode) == ModeMotion || Mode(mode) == ModeSchedule {
		return mode
	}
	return string(ModeContinuous)
}
