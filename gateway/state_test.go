package gateway

import "testing"

func TestLiveness_FirstObservationIsImmediate(t *testing.T) {
	// Camera vừa đăng ký không nên đợi debounce mới báo online.
	l := NewLiveness()
	changed, state := l.Observe("cam-1", true)
	if !changed || !state {
		t.Errorf("lần quan sát đầu: changed=%v state=%v, muốn true/true", changed, state)
	}
}

func TestLiveness_RequiresConsecutiveTicks(t *testing.T) {
	l := NewLiveness()
	l.Observe("cam-1", true) // chốt online

	if changed, _ := l.Observe("cam-1", false); changed {
		t.Error("tick đầu của lần chuyển đã đổi trạng thái — thiếu debounce")
	}
	changed, state := l.Observe("cam-1", false)
	if !changed || state {
		t.Errorf("tick thứ %d phải chốt offline: changed=%v state=%v",
			stateDebounceTicks, changed, state)
	}
}

func TestLiveness_SingleFlapDoesNotEmit(t *testing.T) {
	// Đây là lý do debounce tồn tại: một nhịp poll rớt giữa hai lần MediaMTX
	// retry (cadence 12-13s) không được biến thành cặp offline/online giả.
	l := NewLiveness()
	l.Observe("cam-1", true)

	l.Observe("cam-1", false) // chớp một nhịp
	if changed, state := l.Observe("cam-1", true); changed || !state {
		t.Errorf("chớp một nhịp rồi hồi: changed=%v state=%v, muốn false/true", changed, state)
	}
	// Lần chuyển đang chờ phải bị huỷ, không tích luỹ.
	if changed, _ := l.Observe("cam-1", false); changed {
		t.Error("bộ đếm pending không được reset khi quan sát khớp trạng thái hiện tại")
	}
}

func TestLiveness_StableStateEmitsOnce(t *testing.T) {
	l := NewLiveness()
	l.Observe("cam-1", true)
	for i := 0; i < 5; i++ {
		if changed, _ := l.Observe("cam-1", true); changed {
			t.Fatalf("tick %d: trạng thái không đổi mà vẫn báo changed", i)
		}
	}
}

func TestLiveness_ForgetResetsToFirstObservation(t *testing.T) {
	l := NewLiveness()
	l.Observe("cam-1", true)
	l.Forget("cam-1")

	if _, known := l.State("cam-1"); known {
		t.Error("Forget không xoá camera")
	}
	if changed, _ := l.Observe("cam-1", false); !changed {
		t.Error("sau Forget, quan sát đầu tiên phải lại là tức thời")
	}
}

func TestOrphanTracker_RequiresConsecutiveAbsence(t *testing.T) {
	o := newOrphanTracker()
	for i := 1; i < orphanPathTicks; i++ {
		if o.Absent("p") {
			t.Fatalf("tick %d đã cho phép xoá, ngưỡng là %d", i, orphanPathTicks)
		}
	}
	if !o.Absent("p") {
		t.Errorf("tick %d phải cho phép xoá", orphanPathTicks)
	}
}

func TestOrphanTracker_PresenceResetsCounter(t *testing.T) {
	// Path xuất hiện lại giữa chừng phải reset — nếu không, một path hoạt động
	// bình thường sẽ bị xoá sau đủ số lần vắng mặt rời rạc.
	o := newOrphanTracker()
	o.Absent("p")
	o.Absent("p")
	o.Present("p")

	for i := 1; i < orphanPathTicks; i++ {
		if o.Absent("p") {
			t.Fatalf("sau Present, tick %d không được cho phép xoá", i)
		}
	}
}
