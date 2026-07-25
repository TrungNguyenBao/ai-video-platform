package api

import (
	"testing"
	"time"
)

func TestRateLimiter_AllowsBurstThenBlocks(t *testing.T) {
	l := newRateLimiter(1, 3)
	base := time.Unix(1_700_000_000, 0)
	l.now = func() time.Time { return base }

	for i := 1; i <= 3; i++ {
		if !l.allow("1.2.3.4") {
			t.Fatalf("request %d trong burst 3 bị chặn", i)
		}
	}
	if l.allow("1.2.3.4") {
		t.Error("request thứ 4 phải bị chặn")
	}
}

func TestRateLimiter_RefillsOverTime(t *testing.T) {
	l := newRateLimiter(2, 2) // 2 token/giây
	now := time.Unix(1_700_000_000, 0)
	l.now = func() time.Time { return now }

	l.allow("ip")
	l.allow("ip")
	if l.allow("ip") {
		t.Fatal("bucket phải cạn")
	}

	now = now.Add(time.Second) // nạp thêm 2 token
	if !l.allow("ip") {
		t.Error("sau 1s phải cho phép lại")
	}
}

func TestRateLimiter_IsolatesKeys(t *testing.T) {
	// Một IP bị chặn không được ảnh hưởng IP khác — nếu không, một client hỏng
	// sẽ khoá cả hệ thống.
	l := newRateLimiter(1, 1)
	now := time.Unix(1_700_000_000, 0)
	l.now = func() time.Time { return now }

	l.allow("a")
	if l.allow("a") {
		t.Fatal("a phải bị chặn")
	}
	if !l.allow("b") {
		t.Error("b bị ảnh hưởng bởi giới hạn của a")
	}
}

func TestRateLimiter_CleanupDropsIdleBuckets(t *testing.T) {
	l := newRateLimiter(1, 2)
	now := time.Unix(1_700_000_000, 0)
	l.now = func() time.Time { return now }

	l.allow("ip")
	if len(l.buckets) != 1 {
		t.Fatalf("buckets = %d", len(l.buckets))
	}
	now = now.Add(time.Hour) // đã nạp đầy lại
	l.cleanup()
	if len(l.buckets) != 0 {
		t.Errorf("bucket đầy lại phải bị xoá, còn %d", len(l.buckets))
	}
}
