package websocket

import (
	"context"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

// clientBuffer là số event giữ lại cho một client chậm trước khi ngắt nó.
//
// Không để 0 (mọi hiccup mạng thành mất event) và không để lớn (một client chết
// giữ event trong bộ nhớ vô hạn). 32 đủ hấp thụ vài giây dồn nén.
const clientBuffer = 32

// Hub phát event tới mọi client đang kết nối.
//
// Không lưu lại lịch sử: client kết nối muộn không nhận được event đã qua. Đây là
// kênh thông báo, không phải nguồn sự thật — trạng thái thật đọc qua REST.
type Hub struct {
	mu      sync.RWMutex
	clients map[*client]struct{}
}

type client struct {
	send chan Event
}

// NewHub tạo hub rỗng.
func NewHub() *Hub {
	return &Hub{clients: map[*client]struct{}{}}
}

// Publish gửi event tới mọi client.
//
// Không bao giờ chặn: client nào đầy buffer sẽ bị bỏ qua event đó và ghi log.
// Chặn ở đây nghĩa là một client treo làm đứng cả reconciler.
func (h *Hub) Publish(e Event) {
	h.mu.RLock()
	defer h.mu.RUnlock()

	for c := range h.clients {
		select {
		case c.send <- e:
		default:
			slog.Warn("client WebSocket chậm, bỏ qua event",
				"event", e.Event, "camera_id", e.CameraID)
		}
	}
}

// PublishFunc trả về hàm phát event dùng cho các package không nên phụ thuộc
// trực tiếp vào hub (vd gateway).
func (h *Hub) PublishFunc() func(name, cameraID string, data map[string]any) {
	return func(name, cameraID string, data map[string]any) {
		h.Publish(NewEvent(name, cameraID, data))
	}
}

// ClientCount trả về số client đang kết nối — dùng cho metrics.
func (h *Hub) ClientCount() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.clients)
}

// Handler nâng cấp HTTP lên WebSocket và phục vụ một client cho tới khi ngắt.
//
// Xác thực JWT do middleware phía trước lo — handler này chỉ chạy khi request đã
// qua được lớp đó.
func (h *Hub) Handler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
			// Control Plane là client duy nhất và gọi từ phía server, không phải
			// từ browser — không cần nới CORS.
			InsecureSkipVerify: false,
		})
		if err != nil {
			slog.Warn("không nâng cấp được WebSocket", "err", err)
			return
		}

		c := &client{send: make(chan Event, clientBuffer)}
		h.add(c)
		defer h.remove(c)

		ctx := conn.CloseRead(r.Context()) // phát hiện client đóng kết nối
		defer conn.Close(websocket.StatusNormalClosure, "")

		// Ping định kỳ: không có nó, một client chết vì mạng đứt sẽ chiếm slot cho
		// tới khi TCP timeout — có thể hàng chục phút.
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				return

			case e := <-c.send:
				writeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
				err := wsjson.Write(writeCtx, conn, e)
				cancel()
				if err != nil {
					slog.Warn("ghi WebSocket thất bại, ngắt client", "err", err)
					return
				}

			case <-ticker.C:
				pingCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
				err := conn.Ping(pingCtx)
				cancel()
				if err != nil {
					slog.Info("client WebSocket không phản hồi ping, ngắt")
					return
				}
			}
		}
	}
}

func (h *Hub) add(c *client) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.clients[c] = struct{}{}
}

func (h *Hub) remove(c *client) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.clients, c)
}
