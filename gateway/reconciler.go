package gateway

import (
	"context"
	"log/slog"
	"time"

	"github.com/ai-retail/ai-video-platform/internal/redact"
	"github.com/ai-retail/ai-video-platform/metadata"
)

// reconcileInterval là chu kỳ đối chiếu DB với MediaMTX.
// 2s với 6 camera là rẻ; poll đơn giản hơn nhiều so với theo dõi sự kiện.
const reconcileInterval = 2 * time.Second

// EventFunc phát một sự kiện hạ tầng.
// Kiểu hàm chứ không phải interface để gateway không phải phụ thuộc package websocket.
type EventFunc func(name, cameraID string, data map[string]any)

// Stats là bộ đếm cho metrics và chẩn đoán.
type Stats struct {
	SkippedTicks int64 // số chu kỳ bỏ qua vì lỗi đọc DB hoặc MediaMTX
	PathsCreated int64
	PathsDeleted int64
}

// Reconciler giữ cấu hình MediaMTX khớp với bảng cameras và theo dõi liveness.
type Reconciler struct {
	client   *Client
	cameras  *metadata.CamerasRepo
	liveness *Liveness
	orphans  *orphanTracker
	emit     EventFunc

	// protected là các path có sẵn trong file cấu hình MediaMTX lúc khởi động.
	// Chúng KHÔNG thuộc quyền quản của media-api và không bao giờ được xoá —
	// xoá chúng tạo vòng lặp đánh nhau vô tận với file config.
	protected map[string]bool

	stats Stats
}

// NewReconciler tạo reconciler. Gọi Prime trước khi Run.
func NewReconciler(c *Client, cams *metadata.CamerasRepo, emit EventFunc) *Reconciler {
	return &Reconciler{
		client:    c,
		cameras:   cams,
		liveness:  NewLiveness(),
		orphans:   newOrphanTracker(),
		emit:      emit,
		protected: map[string]bool{},
	}
}

// Prime chụp lại danh sách path do file cấu hình tạo ra.
//
// Phải chạy TRƯỚC khi media-api tạo path nào, nếu không path của chính ta sẽ bị
// đánh dấu protected và không bao giờ dọn được.
func (r *Reconciler) Prime(ctx context.Context) error {
	names, err := r.client.ListConfiguredPaths(ctx)
	if err != nil {
		return err
	}
	for _, n := range names {
		r.protected[n] = true
	}
	slog.Info("path từ file cấu hình sẽ không bị reconciler đụng tới", "paths", names)
	return nil
}

// Liveness cho phép bên ngoài đọc trạng thái đã công nhận.
func (r *Reconciler) Liveness() *Liveness { return r.liveness }

// Stats trả về bản sao bộ đếm.
func (r *Reconciler) Stats() Stats { return r.stats }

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
		r.stats.SkippedTicks++
		slog.Warn("bỏ qua chu kỳ đối chiếu: không đọc được cameras", "err", err)
		return
	}

	states, err := r.client.ListPaths(ctx)
	if err != nil {
		r.stats.SkippedTicks++
		slog.Warn("bỏ qua chu kỳ đối chiếu: không đọc được path MediaMTX", "err", err)
		return
	}

	byName := make(map[string]PathState, len(states))
	for _, s := range states {
		byName[s.Name] = s
	}
	wanted := make(map[string]bool, len(cams))

	for _, cam := range cams {
		wanted[cam.ExtID] = true
		state, exists := byName[cam.ExtID]
		if !exists {
			r.createPath(ctx, cam)
			continue
		}
		r.observe(ctx, cam.ExtID, state.Ready)
	}

	r.reapOrphans(ctx, byName, wanted)
}

// createPath tạo path còn thiếu trong MediaMTX.
func (r *Reconciler) createPath(ctx context.Context, cam metadata.Camera) {
	alwaysOn := false // sourceOnDemand=false: giữ kết nối thường trực
	record := false   // recording do Phase 3 bật theo policy
	cfg := PathConfig{
		Source:         cam.StreamURL,
		SourceOnDemand: &alwaysOn,
		Record:         &record,
	}
	if err := r.client.AddPath(ctx, cam.ExtID, cfg); err != nil {
		slog.Error("tạo MediaMTX path thất bại",
			"camera_id", cam.ExtID, "stream_url", redact.URL(cam.StreamURL), "err", err)
		return
	}
	r.stats.PathsCreated++
	slog.Info("đã tạo MediaMTX path",
		"camera_id", cam.ExtID, "stream_url", redact.URL(cam.StreamURL))
}

// observe nạp trạng thái ready và phát event khi debounce công nhận đổi.
func (r *Reconciler) observe(ctx context.Context, extID string, ready bool) {
	changed, state := r.liveness.Observe(extID, ready)
	if !changed {
		return
	}

	name, dbState := websocketEventFor(state)
	now := time.Now().UTC()
	if err := r.cameras.SetState(ctx, extID, dbState, now); err != nil {
		// Ghi DB hỏng không được chặn việc phát event: Control Plane cần biết
		// camera vừa chết hơn là cần cột last_state chính xác.
		slog.Error("ghi last_state thất bại", "camera_id", extID, "err", err)
	}
	r.emit(name, extID, map[string]any{"state": string(dbState)})
	slog.Info("camera đổi trạng thái", "camera_id", extID, "state", dbState)
}

// reapOrphans xoá path không còn camera tương ứng, sau khi đủ số tick vắng mặt.
func (r *Reconciler) reapOrphans(ctx context.Context, existing map[string]PathState, wanted map[string]bool) {
	for name := range existing {
		if r.protected[name] {
			continue
		}
		if wanted[name] {
			r.orphans.Present(name)
			continue
		}
		if !r.orphans.Absent(name) {
			continue
		}
		if err := r.client.DeletePath(ctx, name); err != nil {
			slog.Error("xoá MediaMTX path thất bại", "path", name, "err", err)
			continue
		}
		r.orphans.Drop(name)
		r.liveness.Forget(name)
		r.stats.PathsDeleted++
		slog.Info("đã xoá MediaMTX path mồ côi",
			"path", name, "vang_mat_tick", orphanPathTicks)
	}
}

// websocketEventFor ánh xạ trạng thái sang tên event và giá trị lưu DB.
func websocketEventFor(ready bool) (string, metadata.CameraState) {
	if ready {
		return "stream.online", metadata.CameraOnline
	}
	return "stream.offline", metadata.CameraOffline
}
