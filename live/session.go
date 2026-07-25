// Package live cấp phiên xem trực tiếp.
//
// Nó KHÔNG phục vụ byte media. Nó trả về một signed URL trỏ thẳng tới MediaMTX;
// browser kết nối trực tiếp tới đó. Byte không bao giờ đi qua media-api.
package live

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"time"

	"github.com/ai-retail/ai-video-platform/auth"
	"github.com/ai-retail/ai-video-platform/gateway"
	"github.com/ai-retail/ai-video-platform/metadata"
	"github.com/google/uuid"
)

// Cổng MediaMTX theo deploy/mediamtx.yml. Đổi ở đó thì phải đổi ở đây.
const (
	webrtcPort = 8889
	hlsPort    = 8888
)

// Protocol là giao thức client yêu cầu.
type Protocol string

const (
	ProtocolWebRTC Protocol = "webrtc"
	ProtocolHLS    Protocol = "hls"
)

// Errors phân loại để handler ánh xạ sang mã HTTP đúng.
var (
	ErrCameraNotFound = errors.New("camera không tồn tại")
	ErrCameraOffline  = errors.New("camera đang offline")
)

// Session là kết quả trả cho Control Plane.
type Session struct {
	StreamID  string    `json:"streamId"`
	Protocol  Protocol  `json:"protocol"`
	URL       string    `json:"url"`
	ExpiresAt time.Time `json:"expiresAt"`
}

// Issuer cấp phiên live.
type Issuer struct {
	cameras    *metadata.CamerasRepo
	sessions   *metadata.SessionsRepo
	signer     *auth.SignedURLSigner
	liveness   *gateway.Liveness
	publicHost string
	scheme     string
	ttl        time.Duration
}

// NewIssuer tạo issuer.
func NewIssuer(
	cams *metadata.CamerasRepo, sess *metadata.SessionsRepo,
	signer *auth.SignedURLSigner, liveness *gateway.Liveness,
	scheme, publicHost string, ttl time.Duration,
) *Issuer {
	return &Issuer{
		cameras: cams, sessions: sess, signer: signer, liveness: liveness,
		publicHost: publicHost, scheme: scheme, ttl: ttl,
	}
}

// Issue cấp một phiên live cho camera.
//
// Từ chối camera đang offline thay vì cấp URL rác: một URL hợp lệ trỏ tới stream
// không tồn tại khiến client treo chờ, và lỗi hiện ra ở tầng media chứ không phải
// ở API — rất khó lần ra nguyên nhân.
func (i *Issuer) Issue(
	ctx context.Context, cameraExtID string, proto Protocol, audit metadata.AuditEntry,
) (Session, error) {
	cam, err := i.cameras.GetByExtID(ctx, cameraExtID)
	if errors.Is(err, metadata.ErrNotFound) {
		return Session{}, ErrCameraNotFound
	}
	if err != nil {
		return Session{}, err
	}

	// Trạng thái in-memory là nguồn sự thật lúc chạy; cameras.last_state chỉ là
	// bản chiếu và có thể trễ một chu kỳ.
	ready, known := i.liveness.State(cameraExtID)
	if !known || !ready {
		return Session{}, ErrCameraOffline
	}

	// Ký TRƯỚC khi ghi DB. Ngược lại, một lỗi ký sẽ để lại phiên còn sống và một
	// dòng audit cho URL chưa từng được trao đi — đúng kiểu "audit không khớp thực
	// tế" mà transaction trong Issue tồn tại để ngăn.
	//
	// streamID phải có trước khi ký, nên sinh ở đây rồi truyền xuống DB.
	path := gateway.PathName(cameraExtID)
	streamID := uuid.NewString()
	token, err := i.signer.Sign(path, auth.ActionRead, streamID, i.ttl)
	if err != nil {
		return Session{}, err
	}

	audit.Action = string(auth.ActionRead)
	audit.Protocol = string(proto)
	sess, err := i.sessions.Issue(ctx, streamID, cam.ID, string(proto), i.ttl, audit)
	if err != nil {
		return Session{}, err
	}

	return Session{
		StreamID:  sess.ID,
		Protocol:  proto,
		URL:       i.buildURL(path, proto, token),
		ExpiresAt: sess.ExpiresAt,
	}, nil
}

// buildURL dựng URL media trỏ THẲNG tới MediaMTX.
func (i *Issuer) buildURL(path string, proto Protocol, token string) string {
	q := url.Values{"token": {token}}.Encode()
	if proto == ProtocolHLS {
		return fmt.Sprintf("%s://%s:%d/%s/index.m3u8?%s",
			i.scheme, i.publicHost, hlsPort, path, q)
	}
	return fmt.Sprintf("%s://%s:%d/%s/whep?%s",
		i.scheme, i.publicHost, webrtcPort, path, q)
}
