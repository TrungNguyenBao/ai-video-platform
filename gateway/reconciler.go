package gateway

import (
	"context"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/ai-retail/ai-video-platform/internal/redact"
	"github.com/ai-retail/ai-video-platform/metadata"
	"github.com/ai-retail/ai-video-platform/websocket"
)

// reconcileInterval là chu kỳ đối chiếu DB với MediaMTX.
// 2s với 6 camera là rẻ; poll đơn giản hơn nhiều so với theo dõi sự kiện.
const reconcileInterval = 2 * time.Second

// EventFunc phát một sự kiện hạ tầng.
//
// Kiểu hàm chứ không phải interface để reconciler không phụ thuộc vào hub cụ thể
// (dễ test, dễ thay kênh phát). Vẫn import websocket cho danh sách tên event —
// nhân bản chuỗi ở hai nơi thì đổi tên một hằng số sẽ âm thầm không đổi hợp đồng
// trên dây.
type EventFunc func(name, cameraID string, data map[string]any)

// Stats là bộ đếm cho metrics và chẩn đoán.
//
// atomic vì reconciler ghi từ goroutine riêng còn handler metrics (P7) đọc từ
// goroutine HTTP. Dùng int64 trần thì -race chỉ im lặng cho tới khi có người đọc.
type Stats struct {
	SkippedTicks  atomic.Int64 // chu kỳ bỏ qua vì lỗi đọc DB hoặc MediaMTX
	PathsCreated  atomic.Int64
	PathsUpdated  atomic.Int64
	PathsDeleted  atomic.Int64
	RecordToggled atomic.Int64 // số lần đưa cờ record về đúng policy
}

// RecordStateSource cho biết camera nào cần bật ghi.
//
// Interface chứ không phải repo cụ thể: gateway không được biết luật "mode nào
// thì ghi" — đó là của package recording. Ở đây chỉ cần một map ext_id → bool.
type RecordStateSource interface {
	RecordEnabledByCamera(ctx context.Context) (map[string]bool, error)
}

// Reconciler giữ cấu hình MediaMTX khớp với bảng cameras và theo dõi liveness.
type Reconciler struct {
	client   *Client
	cameras  *metadata.CamerasRepo
	records  RecordStateSource
	liveness *Liveness
	orphans  *orphanTracker
	emit     EventFunc

	Stats Stats
}

// NewReconciler tạo reconciler. records nil = không camera nào ghi.
func NewReconciler(c *Client, cams *metadata.CamerasRepo, records RecordStateSource, emit EventFunc) *Reconciler {
	return &Reconciler{
		client:   c,
		cameras:  cams,
		records:  records,
		liveness: NewLiveness(),
		orphans:  newOrphanTracker(),
		emit:     emit,
	}
}

// SeedFromDB nạp trạng thái đã biết từ cameras.last_state.
//
// Không có bước này, mỗi lần restart media-api sẽ phát lại một loạt event trạng
// thái cho toàn bộ camera dù chẳng có gì thay đổi — Control Plane thấy 6 camera
// cùng "đổi trạng thái" mỗi lần deploy.
func (r *Reconciler) SeedFromDB(ctx context.Context) error {
	cams, err := r.cameras.List(ctx)
	if err != nil {
		return err
	}
	n := 0
	for _, c := range cams {
		switch c.LastState {
		case metadata.CameraOnline:
			r.liveness.Seed(c.ExtID, true)
			n++
		case metadata.CameraOffline:
			r.liveness.Seed(c.ExtID, false)
			n++
		}
	}
	slog.Info("nạp trạng thái camera từ DB", "seeded", n, "total", len(cams))
	return nil
}

// Liveness cho phép bên ngoài đọc trạng thái đã công nhận.
func (r *Reconciler) Liveness() *Liveness { return r.liveness }

// Run chạy vòng đối chiếu cho tới khi ctx bị huỷ.
func (r *Reconciler) Run(ctx context.Context) {
	t := time.NewTicker(reconcileInterval)
	defer t.Stop()

	r.tick(ctx) // đừng đợi hết chu kỳ đầu mới đồng bộ
	for {
		select {
		case <-ctx.Done():
			slog.Info("reconciler dừng")
			return
		case <-t.C:
			r.tick(ctx)
		}
	}
}

// tick thực hiện một chu kỳ đối chiếu.
//
// Nguyên tắc bao trùm: đọc thất bại thì BỎ NGUYÊN CHU KỲ. Không có luật này, một
// nhịp Postgres chớp 3s biến thành lệnh xoá toàn bộ path — 6 kết nối RTSP đứt,
// 6 recording bị cắt giữa chừng, sinh ra 6 file cụt.
func (r *Reconciler) tick(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, reconcileInterval*2)
	defer cancel()

	cams, err := r.cameras.List(ctx)
	if err != nil {
		r.Stats.SkippedTicks.Add(1)
		slog.Warn("bỏ qua chu kỳ đối chiếu: không đọc được cameras", "err", err)
		return
	}
	runtime, err := r.client.ListPaths(ctx)
	if err != nil {
		r.Stats.SkippedTicks.Add(1)
		slog.Warn("bỏ qua chu kỳ đối chiếu: không đọc được trạng thái path", "err", err)
		return
	}
	configured, err := r.client.ListConfiguredPaths(ctx)
	if err != nil {
		r.Stats.SkippedTicks.Add(1)
		slog.Warn("bỏ qua chu kỳ đối chiếu: không đọc được cấu hình path", "err", err)
		return
	}

	// Cùng nguyên tắc bỏ chu kỳ: đọc policy hỏng mà vẫn chạy tiếp thì mọi camera
	// bị coi là "không ghi" và reconciler sẽ TẮT recording trên toàn hệ thống chỉ
	// vì Postgres chớp một nhịp.
	recordWanted := map[string]bool{}
	if r.records != nil {
		recordWanted, err = r.records.RecordEnabledByCamera(ctx)
		if err != nil {
			r.Stats.SkippedTicks.Add(1)
			slog.Warn("bỏ qua chu kỳ đối chiếu: không đọc được recording policy", "err", err)
			return
		}
	}

	readyByPath := make(map[string]bool, len(runtime))
	for _, s := range runtime {
		readyByPath[s.Name] = s.Ready
	}
	configByPath := make(map[string]ConfiguredPath, len(configured))
	for _, p := range configured {
		configByPath[p.Name] = p
	}

	wanted := make(map[string]bool, len(cams))
	for _, cam := range cams {
		path := PathName(cam.ExtID)
		wanted[path] = true
		record := recordWanted[cam.ExtID]

		current, exists := configByPath[path]
		switch {
		case !exists:
			r.createPath(ctx, cam, path, record)
			// Path vừa tạo chưa thể ready. Ghi nhận là chưa sẵn sàng thay vì bỏ
			// qua: nếu AddPath cứ thất bại, một camera từng online sẽ đứng mãi ở
			// trạng thái online trong khi thực tế không stream gì.
			r.observe(ctx, cam.ExtID, false)

		case current.Source != cam.StreamURL:
			// Control Plane đổi IP hoặc xoay credential camera. Không patch thì
			// platform quay số cũ vĩnh viễn trong khi DB và API đều báo đã cập nhật.
			r.patchSource(ctx, cam, path)
			r.observe(ctx, cam.ExtID, false)

		default:
			if current.Record != record {
				r.patchRecord(ctx, cam.ExtID, path, record)
			}
			r.observe(ctx, cam.ExtID, readyByPath[path])
		}
	}

	r.reapOrphans(ctx, configured, wanted)
}

// createPath tạo path còn thiếu trong MediaMTX.
func (r *Reconciler) createPath(ctx context.Context, cam metadata.Camera, path string, record bool) {
	alwaysOn := false // sourceOnDemand=false: giữ kết nối thường trực
	cfg := PathConfig{
		Source:         cam.StreamURL,
		SourceOnDemand: &alwaysOn,
		Record:         &record,
	}
	if err := r.client.AddPath(ctx, path, cfg); err != nil {
		slog.Error("tạo MediaMTX path thất bại",
			"camera_id", cam.ExtID, "path", path,
			"stream_url", redact.Sanitize(cam.StreamURL), "err", err)
		return
	}
	r.Stats.PathsCreated.Add(1)
	slog.Info("đã tạo MediaMTX path",
		"camera_id", cam.ExtID, "path", path, "stream_url", redact.Sanitize(cam.StreamURL))
}

// patchSource cập nhật nguồn RTSP khi Control Plane đổi stream_url.
func (r *Reconciler) patchSource(ctx context.Context, cam metadata.Camera, path string) {
	if err := r.client.PatchPath(ctx, path, PathConfig{Source: cam.StreamURL}); err != nil {
		slog.Error("cập nhật nguồn MediaMTX path thất bại",
			"camera_id", cam.ExtID, "path", path,
			"stream_url", redact.Sanitize(cam.StreamURL), "err", err)
		return
	}
	r.Stats.PathsUpdated.Add(1)
	slog.Info("đã cập nhật nguồn MediaMTX path",
		"camera_id", cam.ExtID, "path", path, "stream_url", redact.Sanitize(cam.StreamURL))
}

// patchRecord đưa cờ ghi của path về đúng policy.
//
// Cần chạy mỗi chu kỳ chứ không chỉ lúc đổi policy: cấu hình path do control API
// tạo không được MediaMTX ghi xuống file, nên sau một lần MediaMTX restart, path
// được dựng lại theo pathDefaults (record: no) và camera ngừng ghi trong im lặng
// — không lỗi, không event, chỉ là một lỗ hổng trong timeline phát hiện ra sau
// nhiều ngày.
func (r *Reconciler) patchRecord(ctx context.Context, extID, path string, record bool) {
	if err := r.client.PatchPath(ctx, path, PathConfig{Record: &record}); err != nil {
		slog.Error("cập nhật cờ record thất bại",
			"camera_id", extID, "path", path, "record", record, "err", err)
		return
	}
	r.Stats.RecordToggled.Add(1)
	slog.Info("đã đồng bộ cờ record với policy",
		"camera_id", extID, "path", path, "record", record)
}

// observe nạp trạng thái ready và phát event khi debounce công nhận đổi.
func (r *Reconciler) observe(ctx context.Context, extID string, ready bool) {
	changed, state := r.liveness.Observe(extID, ready)
	if !changed {
		return
	}

	name, dbState := eventForState(state)
	now := time.Now().UTC()
	if err := r.cameras.SetState(ctx, extID, dbState, now); err != nil {
		// Ghi DB hỏng không được chặn việc phát event: Control Plane cần biết
		// camera vừa chết hơn là cần cột last_state chính xác.
		slog.Error("ghi last_state thất bại", "camera_id", extID, "err", err)
	}
	r.emit(name, extID, map[string]any{"state": string(dbState)})
	slog.Info("camera đổi trạng thái", "camera_id", extID, "state", dbState)
}

// reapOrphans xoá path do ta quản mà không còn camera tương ứng.
//
// CHỈ đụng tới path mang managedPrefix. Path từ file cấu hình MediaMTX không bao
// giờ khớp prefix đó nên không cần danh sách bảo vệ riêng — và không có vòng lặp
// đánh nhau khi ai đó thêm path vào file config lúc service đang chạy.
func (r *Reconciler) reapOrphans(ctx context.Context, configured []ConfiguredPath, wanted map[string]bool) {
	for _, p := range configured {
		if _, managed := ExtIDFromPath(p.Name); !managed {
			continue
		}
		if wanted[p.Name] {
			r.orphans.Present(p.Name)
			continue
		}
		if !r.orphans.Absent(p.Name) {
			continue
		}
		if err := r.client.DeletePath(ctx, p.Name); err != nil {
			slog.Error("xoá MediaMTX path thất bại", "path", p.Name, "err", err)
			continue
		}
		r.orphans.Drop(p.Name)
		if extID, ok := ExtIDFromPath(p.Name); ok {
			r.liveness.Forget(extID)
		}
		r.Stats.PathsDeleted.Add(1)
		slog.Info("đã xoá MediaMTX path mồ côi",
			"path", p.Name, "vang_mat_tick", orphanPathTicks)
	}
}

// eventForState ánh xạ trạng thái sang tên event và giá trị lưu DB.
func eventForState(ready bool) (string, metadata.CameraState) {
	if ready {
		return websocket.EventStreamOnline, metadata.CameraOnline
	}
	return websocket.EventStreamOffline, metadata.CameraOffline
}
