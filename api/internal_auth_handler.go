package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/ai-retail/ai-video-platform/auth"
	"github.com/ai-retail/ai-video-platform/gateway"
	"github.com/ai-retail/ai-video-platform/metadata"
)

// mediaMTXAuthRequest là body MediaMTX gửi cho auth hook.
//
// Hình dạng này được GHI LẠI NGUYÊN VĂN ở spike P0, không phải suy đoán từ tài
// liệu. Xem plans/reports/spike-260725-mediamtx-capability-report.md.
//
// CẢNH BÁO: trường `Token` LUÔN RỖNG dù URL có `?token=xxx`. Nó dành cho chế độ
// JWT riêng của MediaMTX. Token của ta phải lấy từ `Query`. Đọc `Token` sẽ khiến
// mọi request bị từ chối với nguyên nhân rất khó lần ra.
type mediaMTXAuthRequest struct {
	Action   string `json:"action"`   // "read" cho live, "playback" cho :9996
	Path     string `json:"path"`     // tên MediaMTX path, vd mp_cam-1
	Protocol string `json:"protocol"` // webrtc | hls | "" (playback)
	Query    string `json:"query"`    // chuỗi query thô — token nằm ở đây
	IP       string `json:"ip"`
	User     string `json:"user"`
	Password string `json:"password"`
	Token    string `json:"token"` // luôn rỗng — xem ghi chú trên
}

// sessionCacheTTL là thời gian nhớ kết quả kiểm tra phiên THÀNH CÔNG.
//
// Vì sao cần: HLS xác thực lại ở MỖI segment và MỖI part. Với LL-HLS
// (PART-TARGET ~0.27s đo trên stack này) một viewer sinh 4-8 lượt gọi hook mỗi
// giây. Không cache thì mỗi segment media tốn một truy vấn JOIN xuống Postgres,
// và vài viewer là đủ tạo tải hàng chục query/giây chỉ để phân quyền.
//
// Đánh đổi: thu hồi phiên có độ trễ tối đa bằng TTL này. 2s là không đáng kể so
// với hạn token 5 phút, và vẫn giữ đúng tính chất "thu hồi được".
const sessionCacheTTL = 2 * time.Second

// failureBudget giới hạn số lần xác thực THẤT BẠI cho mỗi IP nguồn.
//
// Cố tình chỉ đếm thất bại. Giới hạn tổng số request trên listener nội bộ là sai
// nghiêm trọng: mọi lời gọi hợp lệ đến từ đúng một container (MediaMTX), nên
// bucket theo IP thoái hoá thành một bucket toàn cục dùng chung cho mọi camera
// và mọi viewer. Vượt ngưỡng thì MediaMTX nhận non-200, coi là TỪ CHỐI, và
// playback sập cho tất cả — cái limiter dựng để chặn dò token trở thành sự cố.
//
// Đếm thất bại vẫn chặn được oracle dò token (kẻ tấn công chỉ sinh 401) mà không
// bao giờ đụng tới luồng xem hợp lệ.
const (
	failureRatePerSec = 5
	failureBurst      = 20
)

// InternalAuthHandler xác thực signed URL cho MediaMTX.
//
// PHẠM VI: chỉ hiểu body JSON của auth hook MediaMTX. Caddy `forward_auth` gửi
// một dạng KHÁC (GET, body rỗng, đích nằm trong X-Forwarded-Uri) nên hiện chưa
// dùng được đường này — xem phase-05, mục snapshot/export. Nó fail closed nên
// không lộ gì, nhưng đừng tưởng media-files đã có auth.
type InternalAuthHandler struct {
	signer   *auth.SignedURLSigner
	sessions sessionChecker

	failures *rateLimiter

	mu    sync.Mutex
	cache map[string]sessionCacheEntry
}

type sessionCacheEntry struct {
	cameraExtID string
	expires     time.Time
}

// sessionChecker là phần SessionsRepo mà handler này cần.
//
// Interface hẹp để test được toàn bộ ma trận fail-closed mà không cần Postgres —
// nếu không, các nhánh từ chối chỉ được kiểm bằng tay và một refactor lật nhầm
// một nhánh thành 200 sẽ đi qua CI mà không ai thấy.
type sessionChecker interface {
	CheckUsable(ctx context.Context, streamID string) (cameraExtID string, err error)
}

// NewInternalAuthHandler tạo handler.
func NewInternalAuthHandler(s *auth.SignedURLSigner, sess *metadata.SessionsRepo) *InternalAuthHandler {
	return newInternalAuthHandler(s, sess)
}

func newInternalAuthHandler(s *auth.SignedURLSigner, chk sessionChecker) *InternalAuthHandler {
	return &InternalAuthHandler{
		signer:   s,
		sessions: chk,
		failures: newRateLimiter(failureRatePerSec, failureBurst),
		cache:    map[string]sessionCacheEntry{},
	}
}

// checkSession trả về camera của phiên, dùng cache ngắn hạn.
func (h *InternalAuthHandler) checkSession(ctx context.Context, streamID string) (string, error) {
	now := time.Now()

	h.mu.Lock()
	e, ok := h.cache[streamID]
	h.mu.Unlock()
	if ok && now.Before(e.expires) {
		return e.cameraExtID, nil
	}

	camExtID, err := h.sessions.CheckUsable(ctx, streamID)
	if err != nil {
		// KHÔNG cache thất bại: phiên bị thu hồi phải có hiệu lực ngay.
		return "", err
	}

	h.mu.Lock()
	h.cache[streamID] = sessionCacheEntry{cameraExtID: camExtID, expires: now.Add(sessionCacheTTL)}
	// Dọn cơ hội: map chỉ lớn bằng số phiên đang hoạt động trong 2s.
	if len(h.cache) > 1024 {
		for k, v := range h.cache {
			if now.After(v.expires) {
				delete(h.cache, k)
			}
		}
	}
	h.mu.Unlock()
	return camExtID, nil
}

// deny ghi nhận một lần thất bại và trả 401.
func (h *InternalAuthHandler) deny(w http.ResponseWriter, r *http.Request, msg string, args ...any) {
	h.failures.allow(clientIP(r)) // tiêu một token; kết quả dùng ở đầu ServeHTTP
	slog.Warn("auth hook: "+msg, args...)
	w.WriteHeader(http.StatusUnauthorized)
}

// ServeHTTP kiểm tra một lần truy cập media.
//
// Trả 200 để cho phép, 401 để từ chối. MediaMTX và Caddy chỉ hiểu hai kết quả đó.
//
// Fail closed ở MỌI nhánh lỗi: body hỏng, thiếu token, chữ ký sai, phiên đã thu
// hồi, DB không đọc được — tất cả đều 401. Một nhánh lỡ trả 200 là mở toàn bộ
// kho media.
func (h *InternalAuthHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// IP này đã thất bại quá nhiều: từ chối ngay, không tốn crypto lẫn truy vấn DB.
	// Vẫn trả 401 chứ không 429 — MediaMTX chỉ hiểu cho/không cho.
	if !h.failures.allow(clientIP(r)) {
		slog.Warn("auth hook: chặn vì quá nhiều lần thất bại", "ip", clientIP(r))
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	// Không thất bại thì hoàn lại token vừa tiêu — chỉ thất bại mới bị tính.
	refund := true
	defer func() {
		if refund {
			h.failures.refund(clientIP(r))
		}
	}()

	var req mediaMTXAuthRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
		refund = false
		h.deny(w, r, "body không đọc được", "err", err)
		return
	}

	action, ok := actionFor(req.Action)
	if !ok {
		refund = false
		h.deny(w, r, "action không nhận diện được", "action", req.Action, "path", req.Path)
		return
	}

	// Token nằm trong query, KHÔNG phải trường Token (luôn rỗng).
	token := tokenFromQuery(req.Query)
	if token == "" {
		refund = false
		h.deny(w, r, "thiếu token", "path", req.Path, "protocol", req.Protocol)
		return
	}

	streamID, err := h.signer.Verify(token, req.Path, action)
	if err != nil {
		refund = false
		// Lý do chỉ vào log; MediaMTX chỉ cần biết cho hay không.
		h.deny(w, r, "token không hợp lệ",
			"path", req.Path, "protocol", req.Protocol, "ip", req.IP, "reason", err)
		return
	}

	// Chữ ký hợp lệ chưa đủ: phiên phải còn sống. Đây là thứ khiến signed URL
	// thu hồi được thay vì phải chờ hết hạn.
	camExtID, err := h.checkSession(r.Context(), streamID)
	if err != nil {
		refund = false
		if !errors.Is(err, metadata.ErrSessionUnusable) {
			// Lỗi DB, không phải token xấu — vẫn từ chối, nhưng phải báo động.
			slog.Error("auth hook: không kiểm tra được phiên",
				"stream_id", streamID, "path", req.Path, "err", err)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		h.deny(w, r, "phiên không dùng được", "stream_id", streamID, "path", req.Path)
		return
	}

	// Phòng thủ chiều sâu: path trong token phải khớp camera của phiên. Chặn
	// trường hợp token bị ký nhầm path do lỗi lập trình ở phase sau.
	if gateway.PathName(camExtID) != req.Path {
		refund = false
		slog.Error("auth hook: path trong token không khớp camera của phiên",
			"stream_id", streamID, "token_path", req.Path, "session_camera", camExtID)
		w.WriteHeader(http.StatusUnauthorized)
		return
	}

	w.WriteHeader(http.StatusOK)
}

// actionFor ánh xạ action của MediaMTX sang action trong token.
func actionFor(mtxAction string) (auth.Action, bool) {
	switch mtxAction {
	case "read": // WebRTC :8889 và HLS :8888
		return auth.ActionRead, true
	case "playback": // playback server :9996
		return auth.ActionPlayback, true
	default:
		// `publish`, `api`, `metrics` phải nằm trong authHTTPExclude, không tới đây.
		return "", false
	}
}

// tokenFromQuery tách token khỏi chuỗi query thô.
func tokenFromQuery(raw string) string {
	if raw == "" {
		return ""
	}
	v, err := url.ParseQuery(raw)
	if err != nil {
		return ""
	}
	return v.Get("token")
}
