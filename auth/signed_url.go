package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Action là thao tác mà một token cho phép.
//
// Tách riêng theo edge vì spike P0 đo được MediaMTX gửi `action` khác nhau tuỳ
// cổng: `read` cho live (WebRTC :8889, HLS :8888), `playback` cho :9996. Không
// tách thì token xem live dùng được để tải nguyên kho recording.
type Action string

const (
	ActionRead     Action = "read"     // live: WebRTC + HLS
	ActionPlayback Action = "playback" // playback server :9996
	ActionDownload Action = "download" // snapshot/export qua media-files
)

// signedClaims là payload nhúng trong token.
//
// Cố tình nhỏ: token nằm trong query string của URL, và mỗi byte thừa là byte
// lọt vào access log, history trình duyệt, header Referer.
type signedClaims struct {
	Path     string `json:"p"`
	Action   Action `json:"a"`
	Expires  int64  `json:"exp"`
	StreamID string `json:"s"`
}

// MaxTokenTTL là hạn tối đa mà một token được phép mang.
//
// Áp ở cả Sign lẫn Verify: token là thứ duy nhất còn phân quyền theo camera, nên
// hạn dài là cửa sổ phát lại dài tương ứng.
const MaxTokenTTL = time.Hour

// SignedURLSigner ký và kiểm token cho signed URL.
type SignedURLSigner struct {
	secret []byte
}

// NewSignedURLSigner tạo signer.
func NewSignedURLSigner(secret []byte) (*SignedURLSigner, error) {
	if len(secret) < 32 {
		return nil, fmt.Errorf("SIGNING_SECRET quá ngắn (%d byte, tối thiểu 32)", len(secret))
	}
	return &SignedURLSigner{secret: secret}, nil
}

// Errors phân biệt được để caller quyết định log gì. KHÔNG trả chi tiết ra ngoài.
var (
	ErrTokenMalformed = errors.New("token sai định dạng")
	ErrTokenSignature = errors.New("chữ ký không khớp")
	ErrTokenExpired   = errors.New("token đã hết hạn")
	ErrTokenScope     = errors.New("token không dùng được cho path hoặc action này")
)

// Sign tạo token cho một path + action, hết hạn sau ttl.
func (s *SignedURLSigner) Sign(path string, action Action, streamID string, ttl time.Duration) (string, error) {
	if path == "" || streamID == "" {
		return "", errors.New("path và streamID bắt buộc")
	}
	if ttl <= 0 || ttl > MaxTokenTTL {
		return "", fmt.Errorf("ttl phải trong khoảng (0, %s], nhận %s", MaxTokenTTL, ttl)
	}
	payload, err := json.Marshal(signedClaims{
		Path:     path,
		Action:   action,
		Expires:  time.Now().Add(ttl).Unix(),
		StreamID: streamID,
	})
	if err != nil {
		return "", err
	}
	encoded := base64.RawURLEncoding.EncodeToString(payload)
	return encoded + "." + s.mac(encoded), nil
}

// Verify kiểm token và trả về claims đã xác thực.
//
// Thứ tự kiểm tra là có chủ đích: chữ ký TRƯỚC, nội dung SAU. Đọc claim từ dữ
// liệu chưa xác thực rồi mới kiểm chữ ký là để lộ thông tin qua thời gian phản
// hồi và qua nhánh lỗi.
func (s *SignedURLSigner) Verify(token, wantPath string, wantAction Action) (streamID string, err error) {
	encoded, sig, ok := strings.Cut(token, ".")
	if !ok || encoded == "" || sig == "" {
		return "", ErrTokenMalformed
	}
	if subtle.ConstantTimeCompare([]byte(sig), []byte(s.mac(encoded))) != 1 {
		return "", ErrTokenSignature
	}

	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return "", ErrTokenMalformed
	}
	var c signedClaims
	if err := json.Unmarshal(raw, &c); err != nil {
		return "", ErrTokenMalformed
	}

	now := time.Now().Unix()
	if now >= c.Expires {
		return "", ErrTokenExpired
	}
	// Chặn trên cho hạn token. Giới hạn ở config chỉ bảo vệ đường cấp phiên live;
	// P4 (playback) và P5 (download) dùng chung signer này, và một lỗi lập trình
	// ký ra token hạn 10 năm sẽ không có gì bắt được. Kiểm ở tầng verify là chỗ
	// duy nhất mọi đường cấp đều đi qua.
	if c.Expires-now > int64(MaxTokenTTL/time.Second) {
		return "", ErrTokenScope
	}
	// So sánh path chính xác, không phải tiền tố: token cho `mp_cam-1` không được
	// dùng cho `mp_cam-10`.
	if c.Path != wantPath || c.Action != wantAction {
		return "", ErrTokenScope
	}
	if c.StreamID == "" {
		return "", ErrTokenMalformed
	}
	return c.StreamID, nil
}

func (s *SignedURLSigner) mac(encoded string) string {
	m := hmac.New(sha256.New, s.secret)
	m.Write([]byte(encoded))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}
