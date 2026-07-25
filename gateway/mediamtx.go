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
	"strings"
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

// managedPrefix đánh dấu path do media-api tạo và sở hữu.
//
// Vì sao cần: media-api thêm path vào CẤU HÌNH của MediaMTX, nên sau khi restart
// nó không phân biệt được path của chính mình với path do file cấu hình tạo ra.
// Suy ra quyền sở hữu từ một lần chụp lúc khởi động là sai — với
// `restart: unless-stopped`, lần chụp đó luôn chứa path của chính ta.
//
// Prefix khiến quyền sở hữu quyết định được từ mỗi tên path, không cần trạng thái
// nào khác. Nó cũng loại bỏ khả năng một ext_id trùng tên với path trong file
// cấu hình và âm thầm gắn camera vào nguồn của người khác.
//
// Quy ước: path trong deploy/mediamtx.yml KHÔNG BAO GIỜ được bắt đầu bằng "mp_".
const managedPrefix = "mp_"

// PathName trả về tên MediaMTX path cho một camera.
func PathName(extID string) string { return managedPrefix + extID }

// ExtIDFromPath tách ext_id khỏi tên path; ok=false nếu path không do ta quản.
func ExtIDFromPath(pathName string) (string, bool) {
	rest, ok := strings.CutPrefix(pathName, managedPrefix)
	if !ok || rest == "" {
		return "", false
	}
	return rest, true
}

// ConfiguredPath là cấu hình đã lưu của một path (khác với trạng thái runtime).
type ConfiguredPath struct {
	Name   string `json:"name"`
	Source string `json:"source"`
	// Record là cờ ghi đang có hiệu lực. Reconciler cần nó để phát hiện MediaMTX
	// đã mất cấu hình record — path tạo qua control API không tồn tại sau khi
	// MediaMTX khởi động lại.
	Record bool `json:"record"`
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

// ListConfiguredPaths trả về cấu hình đã lưu của mọi path.
//
// Reconciler cần `source` để phát hiện camera đã đổi stream_url — trạng thái
// runtime (`/v3/paths/list`) không cho biết path đang được cấu hình trỏ đi đâu.
func (c *Client) ListConfiguredPaths(ctx context.Context) ([]ConfiguredPath, error) {
	var out struct {
		Items []ConfiguredPath `json:"items"`
	}
	if err := c.do(ctx, http.MethodGet, "/v3/config/paths/list", nil, &out); err != nil {
		return nil, err
	}
	return out.Items, nil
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
