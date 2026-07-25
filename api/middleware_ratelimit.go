package api

import (
	"net/http"
	"sync"
	"time"
)

// rateLimiter là token bucket theo IP nguồn.
//
// Vì sao cần: /internal/auth trả 200 hoặc 401 cho một token bất kỳ — đó chính là
// oracle kẻ tấn công cần để dò. Không giới hạn thì việc dò chỉ còn là vấn đề
// băng thông. Endpoint cấp phiên cũng cần: nó ghi DB mỗi lần gọi.
//
// Cố tình không dùng thư viện: một bucket theo IP là ~40 dòng, và thêm dependency
// cho việc này không đổi lại được gì.
type rateLimiter struct {
	mu      sync.Mutex
	buckets map[string]*bucket
	rate    float64 // token nạp thêm mỗi giây
	burst   float64 // sức chứa tối đa
	now     func() time.Time
}

type bucket struct {
	tokens float64
	last   time.Time
}

func newRateLimiter(ratePerSec, burst float64) *rateLimiter {
	return &rateLimiter{
		buckets: map[string]*bucket{},
		rate:    ratePerSec,
		burst:   burst,
		now:     time.Now,
	}
}

// allow trừ một token của key; false nghĩa là vượt giới hạn.
func (l *rateLimiter) allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()
	b, ok := l.buckets[key]
	if !ok {
		l.buckets[key] = &bucket{tokens: l.burst - 1, last: now}
		return true
	}

	b.tokens += now.Sub(b.last).Seconds() * l.rate
	if b.tokens > l.burst {
		b.tokens = l.burst
	}
	b.last = now

	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// refund trả lại một token cho key.
//
// Dùng khi chỉ muốn tính THẤT BẠI: gọi allow() trước, refund() nếu request hoá
// ra hợp lệ. Giới hạn tổng số request trên listener nội bộ là sai — mọi lời gọi
// hợp lệ đến từ đúng một container, nên bucket theo IP thoái hoá thành một bucket
// toàn cục và việc vượt ngưỡng sẽ chặn luôn luồng xem hợp lệ.
func (l *rateLimiter) refund(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if b, ok := l.buckets[key]; ok && b.tokens < l.burst {
		b.tokens++
	}
}

// cleanup xoá bucket đã đầy lại (không còn mang thông tin) để map không phình
// vô hạn theo số IP từng gọi.
func (l *rateLimiter) cleanup() {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	for k, b := range l.buckets {
		if b.tokens+now.Sub(b.last).Seconds()*l.rate >= l.burst {
			delete(l.buckets, k)
		}
	}
}

// RateLimit giới hạn số request theo IP nguồn.
func RateLimit(ratePerSec, burst float64, next http.Handler) http.Handler {
	l := newRateLimiter(ratePerSec, burst)

	go func() {
		t := time.NewTicker(5 * time.Minute)
		defer t.Stop()
		for range t.C {
			l.cleanup()
		}
	}()

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !l.allow(clientIP(r)) {
			w.Header().Set("Retry-After", "1")
			writeError(w, http.StatusTooManyRequests, "rate_limited",
				"quá nhiều request, thử lại sau")
			return
		}
		next.ServeHTTP(w, r)
	})
}
