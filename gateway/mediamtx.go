// Package gateway điều khiển MediaMTX qua control API và giám sát trạng thái path.
//
// Đây là ranh giới duy nhất media-api chạm tới MediaMTX. Byte media không bao giờ
// đi qua package này — chỉ cấu hình và trạng thái.
package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

// PathConfig là tập cấu hình media-api quản cho mỗi path.
//
// Cố tình hẹp: chỉ những trường thực sự đặt. MediaMTX có hàng chục tuỳ chọn khác
// và PATCH chỉ đụng tới trường được gửi, nên struct rộng hơn sẽ vô tình ghi đè
// giá trị mặc định bằng zero value.
type PathConfig struct {
	Name           string `json:"name,omitempty"`
	Source         string `json:"source,omitempty"`
	SourceOnDemand *bool  `json:"sourceOnDemand,omitempty"`
	Record         *bool  `json:"record,omitempty"`
}

// PathState là trạng thái runtime của một path.
type PathState struct {
	Name  string `json:"name"`
	Ready bool   `json:"ready"`
	// ReadyTime nil khi path chưa từng sẵn sàng.
	ReadyTime *time.Time `json:"readyTime"`
	Tracks    []string   `json:"tracks"`
	Readers   []struct {
		Type string `json:"type"`
		ID   string `json:"id"`
	} `json:"readers"`
	BytesReceived int64 `json:"bytesReceived"`
}

// Client gọi MediaMTX control API.
type Client struct {
	baseURL string
	http    *http.Client
}

// NewClient tạo client trỏ tới control API, vd http://mediamtx:9997
func NewClient(baseURL string) *Client {
	return &Client{
		baseURL: baseURL,
		// Timeout ngắn: reconciler chạy mỗi 2s, một lời gọi treo lâu hơn thế sẽ
		// dồn các chu kỳ sau lên nhau.
		http: &http.Client{Timeout: 5 * time.Second},
	}
}

// ErrPathNotFound trả về khi path không tồn tại.
var ErrPathNotFound = errors.New("path không tồn tại")

// ListPaths trả về trạng thái runtime của mọi path.
func (c *Client) ListPaths(ctx context.Context) ([]PathState, error) {
	var out struct {
		Items []PathState `json:"items"`
	}
	if err := c.do(ctx, http.MethodGet, "/v3/paths/list", nil, &out); err != nil {
		return nil, err
	}
	return out.Items, nil
}

// ListConfiguredPaths trả về tên các path có trong cấu hình.
//
// Reconciler gọi hàm này MỘT LẦN lúc khởi động để chụp lại danh sách path do file
// config tạo ra. Những path đó không bao giờ được xoá — chúng không thuộc quyền
// quản của media-api, và xoá chúng sẽ tạo vòng lặp đánh nhau với file cấu hình.
func (c *Client) ListConfiguredPaths(ctx context.Context) ([]string, error) {
	var out struct {
		Items []struct {
			Name string `json:"name"`
		} `json:"items"`
	}
	if err := c.do(ctx, http.MethodGet, "/v3/config/paths/list", nil, &out); err != nil {
		return nil, err
	}
	names := make([]string, 0, len(out.Items))
	for _, i := range out.Items {
		names = append(names, i.Name)
	}
	return names, nil
}

// AddPath tạo path mới.
func (c *Client) AddPath(ctx context.Context, name string, cfg PathConfig) error {
	return c.do(ctx, http.MethodPost, "/v3/config/paths/add/"+url.PathEscape(name), cfg, nil)
}

// PatchPath cập nhật một phần cấu hình path.
func (c *Client) PatchPath(ctx context.Context, name string, cfg PathConfig) error {
	return c.do(ctx, http.MethodPatch, "/v3/config/paths/patch/"+url.PathEscape(name), cfg, nil)
}

// DeletePath xoá path.
func (c *Client) DeletePath(ctx context.Context, name string) error {
	return c.do(ctx, http.MethodDelete, "/v3/config/paths/delete/"+url.PathEscape(name), nil, nil)
}

// Ping kiểm tra control API còn phản hồi — dùng cho /readyz.
func (c *Client) Ping(ctx context.Context) error {
	_, err := c.ListPaths(ctx)
	return err
}

func (c *Client) do(ctx context.Context, method, path string, body, out any) error {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("mã hoá body: %w", err)
		}
		rdr = bytes.NewReader(b)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, rdr)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("gọi MediaMTX %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return ErrPathNotFound
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// Đọc giới hạn: thân lỗi của MediaMTX ngắn, không cần nuốt cả stream.
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("MediaMTX %s %s trả %d: %s", method, path, resp.StatusCode, bytes.TrimSpace(msg))
	}
	if out == nil {
		return nil
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("giải mã phản hồi %s: %w", path, err)
	}
	return nil
}
