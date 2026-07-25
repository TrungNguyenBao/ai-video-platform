package gateway

import "sync"

// stateDebounceTicks là số chu kỳ liên tiếp phải cùng chiều trước khi công nhận
// một lần chuyển trạng thái.
//
// Vì sao cần: reconciler poll mỗi 2s, còn MediaMTX retry nguồn RTSP mỗi 12–13s
// (đo ở spike S5). Một nhịp poll rớt hoặc một lần `ready` chớp giữa hai lần retry
// sẽ phát ra cặp offline/online giả. Control Plane thấy camera nhấp nháy trong
// khi thực tế không có gì xảy ra.
//
// 2 tick = 4s, vẫn dưới cadence retry 12–13s nên không che mất sự cố thật.
const stateDebounceTicks = 2

// orphanPathTicks là số chu kỳ một path phải vắng mặt khỏi danh sách camera
// trước khi bị xoá.
//
// Vì sao cần: xoá ngay ở chu kỳ đầu biến một nhịp đọc DB bất thường thành lệnh
// xoá hàng loạt. 5 tick = 10s độ trễ khi decommission camera — cái giá rất rẻ.
const orphanPathTicks = 5

// Liveness theo dõi trạng thái sống/chết của camera trong bộ nhớ.
//
// Đây là nguồn sự thật lúc chạy. `cameras.last_state` chỉ là bản chiếu để Control
// Plane đọc và để giữ lại qua restart.
//
// KHÔNG dùng stream_sessions cho việc này: bảng đó mang ngữ nghĩa phiên xem, và
// mỗi lần cấp live session lại chèn row mới — reconciler so với "row gần nhất" sẽ
// thấy trạng thái nhảy loạn.
type Liveness struct {
	mu sync.Mutex
	// confirmed là trạng thái đã qua debounce.
	confirmed map[string]bool
	// pending theo dõi lần chuyển đang chờ đủ số tick.
	pending map[string]pendingState
	// known đánh dấu camera đã có trạng thái được công nhận.
	known map[string]bool
}

// pendingState là giá trị đang chờ xác nhận và số tick liên tiếp đã quan sát được nó.
type pendingState struct {
	value bool
	count int
}

// NewLiveness tạo bộ theo dõi rỗng.
func NewLiveness() *Liveness {
	return &Liveness{
		confirmed: map[string]bool{},
		pending:   map[string]pendingState{},
		known:     map[string]bool{},
	}
}

// Observe nạp một lần quan sát và cho biết trạng thái có được công nhận đổi không.
//
// changed=true nghĩa là đã đủ tick liên tiếp; caller nên phát event và ghi DB.
//
// MỌI lần chuyển đều qua debounce, kể cả lần đầu tiên thấy camera. Chốt ngay ở
// lần quan sát đầu nghe có vẻ tiết kiệm 4s, nhưng path vừa tạo luôn chưa ready
// (kết nối RTSP chưa xong) — nên camera vừa đăng ký sẽ phát stream.offline rồi
// stream.online vài giây sau, đúng kiểu nhiễu mà debounce sinh ra để chặn.
func (l *Liveness) Observe(camera string, ready bool) (changed bool, state bool) {
	l.mu.Lock()
	defer l.mu.Unlock()

	// Quan sát khớp trạng thái đã công nhận — huỷ mọi lần chuyển đang chờ.
	if l.known[camera] && l.confirmed[camera] == ready {
		delete(l.pending, camera)
		return false, ready
	}

	p, ok := l.pending[camera]
	if !ok || p.value != ready {
		p = pendingState{value: ready, count: 1}
	} else {
		p.count++
	}
	l.pending[camera] = p

	if p.count < stateDebounceTicks {
		return false, l.confirmed[camera]
	}

	l.confirmed[camera] = ready
	l.known[camera] = true
	delete(l.pending, camera)
	return true, ready
}

// Seed nạp trạng thái đã biết trước (từ cameras.last_state lúc khởi động) mà
// KHÔNG coi đó là một lần chuyển trạng thái.
//
// Không có bước này, mỗi lần restart media-api sẽ phát lại một loạt event cho
// toàn bộ camera dù chẳng có gì thay đổi.
func (l *Liveness) Seed(camera string, ready bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.known[camera] = true
	l.confirmed[camera] = ready
	delete(l.pending, camera)
}

// Forget xoá camera khỏi bộ theo dõi (khi camera bị gỡ đăng ký).
func (l *Liveness) Forget(camera string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.confirmed, camera)
	delete(l.pending, camera)
	delete(l.known, camera)
}

// State trả về trạng thái đã công nhận.
func (l *Liveness) State(camera string) (ready, known bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.confirmed[camera], l.known[camera]
}

// orphanTracker đếm số tick liên tiếp một path vắng mặt khỏi danh sách camera.
type orphanTracker struct {
	missing map[string]int
}

func newOrphanTracker() *orphanTracker {
	return &orphanTracker{missing: map[string]int{}}
}

// Absent ghi nhận path vắng mặt thêm một tick; trả true khi đủ ngưỡng để xoá.
func (o *orphanTracker) Absent(path string) bool {
	o.missing[path]++
	return o.missing[path] >= orphanPathTicks
}

// Present xoá bộ đếm khi path xuất hiện trở lại.
func (o *orphanTracker) Present(path string) {
	delete(o.missing, path)
}

// Drop quên hẳn một path (sau khi đã xoá).
func (o *orphanTracker) Drop(path string) {
	delete(o.missing, path)
}
