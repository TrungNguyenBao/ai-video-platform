package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ai-retail/ai-video-platform/auth"
	"github.com/ai-retail/ai-video-platform/metadata"
)

// fakeChecker thay SessionsRepo để test không cần Postgres.
type fakeChecker struct {
	camera string
	err    error
	calls  int
}

func (f *fakeChecker) CheckUsable(context.Context, string) (string, error) {
	f.calls++
	return f.camera, f.err
}

func newTestHandler(t *testing.T, chk sessionChecker) (*InternalAuthHandler, *auth.SignedURLSigner) {
	t.Helper()
	signer, err := auth.NewSignedURLSigner([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	return newInternalAuthHandler(signer, chk), signer
}

func post(h http.Handler, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/internal/auth", strings.NewReader(body))
	req.RemoteAddr = "172.25.0.2:5000"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func hookBody(action, path, query string) string {
	return fmt.Sprintf(
		`{"action":%q,"path":%q,"protocol":"webrtc","query":%q,"ip":"1.2.3.4","token":""}`,
		action, path, query)
}

func TestInternalAuth_AllowsValidToken(t *testing.T) {
	chk := &fakeChecker{camera: "cam-1"}
	h, signer := newTestHandler(t, chk)
	tok, _ := signer.Sign("mp_cam-1", auth.ActionRead, "s-1", time.Minute)

	if rec := post(h, hookBody("read", "mp_cam-1", "token="+tok)); rec.Code != http.StatusOK {
		t.Errorf("token hợp lệ = %d, want 200", rec.Code)
	}
}

func TestInternalAuth_DeniesEveryBadInput(t *testing.T) {
	chk := &fakeChecker{camera: "cam-1"}
	h, signer := newTestHandler(t, chk)
	tok, _ := signer.Sign("mp_cam-1", auth.ActionRead, "s-1", time.Minute)

	cases := []struct{ name, body string }{
		{"body rỗng", ""},
		{"body không phải JSON", "khong-phai-json"},
		{"body là mảng", "[]"},
		{"thiếu token", hookBody("read", "mp_cam-1", "")},
		{"token rác", hookBody("read", "mp_cam-1", "token=abc.def")},
		{"action không biết", hookBody("publish", "mp_cam-1", "token="+tok)},
		{"action gần đúng", hookBody("READ", "mp_cam-1", "token="+tok)},
		{"action thừa space", hookBody("read ", "mp_cam-1", "token="+tok)},
		{"path camera khác", hookBody("read", "mp_cam-2", "token="+tok)},
		{"path khác hoa thường", hookBody("read", "MP_CAM-1", "token="+tok)},
		{"action sai với token", hookBody("playback", "mp_cam-1", "token="+tok)},
		{"query không parse được", hookBody("read", "mp_cam-1", "%zz")},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if rec := post(h, c.body); rec.Code != http.StatusUnauthorized {
				t.Errorf("= %d, want 401", rec.Code)
			}
		})
	}
}

func TestInternalAuth_DeniesRevokedSession(t *testing.T) {
	// Chữ ký hợp lệ nhưng phiên đã thu hồi. Đây là tính chất khiến signed URL
	// thu hồi được thay vì phải chờ hết hạn.
	chk := &fakeChecker{err: metadata.ErrSessionUnusable}
	h, signer := newTestHandler(t, chk)
	tok, _ := signer.Sign("mp_cam-1", auth.ActionRead, "s-1", time.Minute)

	if rec := post(h, hookBody("read", "mp_cam-1", "token="+tok)); rec.Code != http.StatusUnauthorized {
		t.Errorf("phiên đã thu hồi = %d, want 401", rec.Code)
	}
}

func TestInternalAuth_DeniesOnDatabaseError(t *testing.T) {
	// Lỗi DB phải fail CLOSED. Trả 200 khi không kiểm tra được phiên là mở toàn
	// bộ kho media mỗi lần Postgres hắt hơi.
	chk := &fakeChecker{err: errors.New("connection refused")}
	h, signer := newTestHandler(t, chk)
	tok, _ := signer.Sign("mp_cam-1", auth.ActionRead, "s-1", time.Minute)

	if rec := post(h, hookBody("read", "mp_cam-1", "token="+tok)); rec.Code != http.StatusUnauthorized {
		t.Errorf("lỗi DB = %d, want 401", rec.Code)
	}
}

func TestInternalAuth_DeniesWhenSessionCameraMismatchesTokenPath(t *testing.T) {
	// Phòng thủ chiều sâu: token ký cho mp_cam-1 nhưng phiên thuộc camera khác.
	chk := &fakeChecker{camera: "cam-999"}
	h, signer := newTestHandler(t, chk)
	tok, _ := signer.Sign("mp_cam-1", auth.ActionRead, "s-1", time.Minute)

	if rec := post(h, hookBody("read", "mp_cam-1", "token="+tok)); rec.Code != http.StatusUnauthorized {
		t.Errorf("phiên thuộc camera khác = %d, want 401", rec.Code)
	}
}

func TestInternalAuth_CachesSuccessfulSessionLookup(t *testing.T) {
	// HLS xác thực lại mỗi segment. Không cache thì mỗi segment là một truy vấn
	// JOIN xuống Postgres.
	chk := &fakeChecker{camera: "cam-1"}
	h, signer := newTestHandler(t, chk)
	tok, _ := signer.Sign("mp_cam-1", auth.ActionRead, "s-1", time.Minute)

	for i := 0; i < 5; i++ {
		if rec := post(h, hookBody("read", "mp_cam-1", "token="+tok)); rec.Code != http.StatusOK {
			t.Fatalf("lần %d = %d, want 200", i, rec.Code)
		}
	}
	if chk.calls != 1 {
		t.Errorf("truy vấn DB %d lần cho 5 request giống nhau, want 1", chk.calls)
	}
}

func TestInternalAuth_DoesNotCacheFailures(t *testing.T) {
	// Phiên bị thu hồi phải có hiệu lực ngay, không đợi cache hết hạn.
	chk := &fakeChecker{err: metadata.ErrSessionUnusable}
	h, signer := newTestHandler(t, chk)
	tok, _ := signer.Sign("mp_cam-1", auth.ActionRead, "s-1", time.Minute)

	for i := 0; i < 3; i++ {
		post(h, hookBody("read", "mp_cam-1", "token="+tok))
	}
	if chk.calls != 3 {
		t.Errorf("thất bại bị cache: %d truy vấn cho 3 request, want 3", chk.calls)
	}
}

func TestInternalAuth_ValidTrafficIsNotRateLimited(t *testing.T) {
	// Đây là bẫy quan trọng nhất: mọi lời gọi hợp lệ đến từ ĐÚNG MỘT container,
	// nên giới hạn theo IP tổng số request sẽ chặn chính luồng xem hợp lệ. Với
	// LL-HLS một viewer sinh nhiều request mỗi giây.
	chk := &fakeChecker{camera: "cam-1"}
	h, signer := newTestHandler(t, chk)
	tok, _ := signer.Sign("mp_cam-1", auth.ActionRead, "s-1", time.Minute)

	for i := 0; i < 500; i++ {
		if rec := post(h, hookBody("read", "mp_cam-1", "token="+tok)); rec.Code != http.StatusOK {
			t.Fatalf("request hợp lệ thứ %d bị từ chối (%d) — limiter đang chặn "+
				"luồng xem hợp lệ", i, rec.Code)
		}
	}
}

func TestInternalAuth_RepeatedFailuresGetBlocked(t *testing.T) {
	// Ngược lại: dò token chỉ sinh thất bại, và phải bị chặn.
	chk := &fakeChecker{camera: "cam-1"}
	h, _ := newTestHandler(t, chk)

	blocked := 0
	for i := 0; i < 100; i++ {
		if rec := post(h, hookBody("read", "mp_cam-1", "token=sai.roi")); rec.Code == http.StatusUnauthorized {
			blocked++
		}
	}
	if blocked != 100 {
		t.Errorf("chỉ %d/100 lần dò bị từ chối", blocked)
	}
	// Sau khi vượt ngưỡng, handler phải chặn sớm — không còn tốn crypto.
	if chk.calls != 0 {
		t.Errorf("token sai không được chạm tới DB, nhưng có %d lần", chk.calls)
	}
}
