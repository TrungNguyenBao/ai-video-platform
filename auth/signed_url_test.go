package auth

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

const testSecret = "0123456789abcdef0123456789abcdef" // 32 byte

func newSigner(t *testing.T) *SignedURLSigner {
	t.Helper()
	s, err := NewSignedURLSigner([]byte(testSecret))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestNewSignedURLSigner_RejectsShortSecret(t *testing.T) {
	if _, err := NewSignedURLSigner([]byte("short")); err == nil {
		t.Error("secret ngắn phải bị từ chối")
	}
}

func TestSignVerify_RoundTrip(t *testing.T) {
	s := newSigner(t)
	tok, err := s.Sign("mp_cam-1", ActionRead, "stream-abc", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.Verify(tok, "mp_cam-1", ActionRead)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if got != "stream-abc" {
		t.Errorf("streamID = %q, want stream-abc", got)
	}
}

func TestVerify_RejectsTamperedSignature(t *testing.T) {
	s := newSigner(t)
	tok, _ := s.Sign("mp_cam-1", ActionRead, "s1", time.Minute)

	// Đổi một ký tự trong phần chữ ký.
	i := strings.LastIndex(tok, ".")
	sig := []byte(tok[i+1:])
	if sig[0] == 'A' {
		sig[0] = 'B'
	} else {
		sig[0] = 'A'
	}
	if _, err := s.Verify(tok[:i+1]+string(sig), "mp_cam-1", ActionRead); !errors.Is(err, ErrTokenSignature) {
		t.Errorf("chữ ký sửa đổi: err = %v, want ErrTokenSignature", err)
	}
}

func TestVerify_RejectsTamperedPayload(t *testing.T) {
	// Đổi payload để trỏ sang camera khác — chữ ký phải phát hiện.
	s := newSigner(t)
	tok, _ := s.Sign("mp_cam-1", ActionRead, "s1", time.Minute)
	other, _ := s.Sign("mp_cam-2", ActionRead, "s1", time.Minute)

	mixed := strings.Split(other, ".")[0] + "." + strings.Split(tok, ".")[1]
	if _, err := s.Verify(mixed, "mp_cam-2", ActionRead); !errors.Is(err, ErrTokenSignature) {
		t.Errorf("ghép payload+chữ ký khác nhau: err = %v, want ErrTokenSignature", err)
	}
}

// craft dựng token với exp tuỳ ý, bỏ qua kiểm tra TTL của Sign.
// Mô phỏng kẻ tấn công có khoá ký, hoặc một lỗi lập trình ở phase sau.
func craft(t *testing.T, s *SignedURLSigner, path string, a Action, streamID string, exp int64) string {
	t.Helper()
	payload, err := json.Marshal(signedClaims{Path: path, Action: a, Expires: exp, StreamID: streamID})
	if err != nil {
		t.Fatal(err)
	}
	enc := base64.RawURLEncoding.EncodeToString(payload)
	return enc + "." + s.mac(enc)
}

func TestVerify_RejectsExpired(t *testing.T) {
	s := newSigner(t)
	tok := craft(t, s, "mp_cam-1", ActionRead, "s1", time.Now().Add(-time.Second).Unix())
	if _, err := s.Verify(tok, "mp_cam-1", ActionRead); !errors.Is(err, ErrTokenExpired) {
		t.Errorf("token hết hạn: err = %v, want ErrTokenExpired", err)
	}
}

func TestSign_RejectsTTLOutsideBounds(t *testing.T) {
	s := newSigner(t)
	for _, ttl := range []time.Duration{0, -time.Second, MaxTokenTTL + time.Second, 24 * time.Hour} {
		if _, err := s.Sign("mp_cam-1", ActionRead, "s1", ttl); err == nil {
			t.Errorf("Sign chấp nhận ttl=%s", ttl)
		}
	}
}

func TestVerify_RejectsExcessiveLifetime(t *testing.T) {
	// Giới hạn TTL ở config chỉ bảo vệ đường cấp phiên live. P4 (playback) và P5
	// (download) dùng chung signer, nên chặn trên phải nằm ở tầng verify — chỗ
	// duy nhất mọi đường cấp đều đi qua.
	s := newSigner(t)
	for _, exp := range []int64{
		time.Now().Add(2 * MaxTokenTTL).Unix(),
		9999999999, // năm 2286
		1<<62 - 1,  // gần tràn
	} {
		tok := craft(t, s, "mp_cam-1", ActionRead, "s1", exp)
		if _, err := s.Verify(tok, "mp_cam-1", ActionRead); err == nil {
			t.Errorf("token hạn tới %d được chấp nhận", exp)
		}
	}
}

func TestVerify_RejectsWrongCamera(t *testing.T) {
	// Đây là lớp phân quyền theo camera DUY NHẤT còn lại sau quyết định JWT tối
	// giản. Nếu nó thủng thì không còn gì chặn xem camera của người khác.
	s := newSigner(t)
	tok, _ := s.Sign("mp_cam-1", ActionRead, "s1", time.Minute)
	if _, err := s.Verify(tok, "mp_cam-2", ActionRead); !errors.Is(err, ErrTokenScope) {
		t.Errorf("token camera khác: err = %v, want ErrTokenScope", err)
	}
}

func TestVerify_RejectsPrefixCollision(t *testing.T) {
	// So sánh path phải chính xác, không phải tiền tố: mp_cam-1 vs mp_cam-10.
	s := newSigner(t)
	tok, _ := s.Sign("mp_cam-1", ActionRead, "s1", time.Minute)
	if _, err := s.Verify(tok, "mp_cam-10", ActionRead); !errors.Is(err, ErrTokenScope) {
		t.Errorf("mp_cam-1 dùng cho mp_cam-10: err = %v, want ErrTokenScope", err)
	}
}

func TestVerify_RejectsWrongAction(t *testing.T) {
	// Token xem live không được dùng để tải recording.
	s := newSigner(t)
	tok, _ := s.Sign("mp_cam-1", ActionRead, "s1", time.Minute)
	for _, a := range []Action{ActionPlayback, ActionDownload} {
		if _, err := s.Verify(tok, "mp_cam-1", a); !errors.Is(err, ErrTokenScope) {
			t.Errorf("action %s: err = %v, want ErrTokenScope", a, err)
		}
	}
}

func TestVerify_RejectsMalformed(t *testing.T) {
	s := newSigner(t)
	for _, tok := range []string{
		"", ".", "abc", "abc.", ".abc", "not-base64!!.sig",
		strings.Split(mustSign(t, s), ".")[0], // thiếu chữ ký
	} {
		if _, err := s.Verify(tok, "mp_cam-1", ActionRead); err == nil {
			t.Errorf("token %q được chấp nhận", tok)
		}
	}
}

func TestVerify_RejectsTokenFromDifferentSecret(t *testing.T) {
	s1 := newSigner(t)
	s2, _ := NewSignedURLSigner([]byte("ffffffffffffffffffffffffffffffff"))
	tok, _ := s2.Sign("mp_cam-1", ActionRead, "s1", time.Minute)

	if _, err := s1.Verify(tok, "mp_cam-1", ActionRead); !errors.Is(err, ErrTokenSignature) {
		t.Errorf("token ký bằng secret khác: err = %v, want ErrTokenSignature", err)
	}
}

func TestSign_TokenCarriesNoSecret(t *testing.T) {
	// Token nằm trong query string và sẽ vào access log ở đâu đó.
	s := newSigner(t)
	tok, _ := s.Sign("mp_cam-1", ActionRead, "s1", time.Minute)
	if strings.Contains(tok, testSecret) {
		t.Error("token chứa chính secret")
	}
}

func mustSign(t *testing.T, s *SignedURLSigner) string {
	t.Helper()
	tok, err := s.Sign("mp_cam-1", ActionRead, "s1", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}
