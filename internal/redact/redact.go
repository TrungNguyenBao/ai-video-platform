// Package redact che thông tin nhạy cảm trước khi ghi log, metric label, hay
// body lỗi.
//
// Tồn tại vì stream_url của camera có dạng rtsp://user:pass@host/path — lộ nó
// vào log là lộ credential camera. Ba đích cần che, không chỉ log: log, nhãn
// metric, và body lỗi trả về client.
package redact

import (
	"strconv"
	"strings"
)

const mask = "***"

// URL che phần userinfo trong URL, giữ nguyên phần còn lại để còn debug được.
//
//	rtsp://admin:s3cret@10.0.0.5:554/stream → rtsp://***:***@10.0.0.5:554/stream
//	rtsp://admin@10.0.0.5:554/stream        → rtsp://***@10.0.0.5:554/stream
//	rtsp://10.0.0.5:554/stream              → không đổi
//
// Cố tình KHÔNG dùng net/url.URL.String() để dựng lại: nó percent-encode dấu *
// thành %2A, biến log thành rtsp://%2A%2A%2A:%2A%2A%2A@... — vẫn che được nhưng
// không đọc nổi.
//
// Cắt chuỗi trực tiếp cũng có lợi thứ hai: chuỗi hỏng không parse được vẫn được
// che, thay vì trả về nguyên trạng. Trả nguyên trạng là đúng cái lỗi package này
// tồn tại để phòng.
func URL(raw string) string {
	if raw == "" {
		return ""
	}
	schemeEnd := strings.Index(raw, "//")
	if schemeEnd < 0 {
		return raw
	}
	rest := raw[schemeEnd+2:]

	// Userinfo chỉ tồn tại trong phần authority — kết thúc ở / ? hoặc # đầu tiên.
	// Không giới hạn phạm vi thì "rtsp://host/path@1" bị hiểu nhầm là có credential.
	authEnd := len(rest)
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		authEnd = i
	}
	authority := rest[:authEnd]

	// LastIndex: password chưa encode có thể chứa chính dấu @.
	at := strings.LastIndex(authority, "@")
	if at < 0 {
		return raw
	}

	masked := mask
	if strings.Contains(authority[:at], ":") {
		masked = mask + ":" + mask
	}
	return raw[:schemeEnd+2] + masked + rest[at:]
}

// sensitiveQueryKeys là các tham số query không bao giờ được vào log.
// `token` là quan trọng nhất: sau quyết định JWT tối giản, signed URL là lớp
// phân quyền theo camera DUY NHẤT còn lại, và token phát lại được trong TTL.
var sensitiveQueryKeys = []string{"token", "sig", "signature", "access_token", "password", "pass"}

// QueryParams che giá trị của các tham số query nhạy cảm trong một chuỗi bất kỳ.
//
// Hoạt động trên chuỗi thô chứ không parse URL, nên dùng được cho cả URL đầy đủ,
// chuỗi query trần (dạng MediaMTX gửi trong body auth hook), và dòng lệnh ffmpeg
// có nhiều URL.
func QueryParams(raw string) string {
	if raw == "" {
		return ""
	}
	out := raw
	for _, key := range sensitiveQueryKeys {
		out = maskParam(out, key)
	}
	return out
}

// maskParam thay giá trị của mọi lần xuất hiện `key=...` bằng mask.
func maskParam(s, key string) string {
	var b strings.Builder
	i := 0
	for {
		idx := indexParam(s[i:], key)
		if idx < 0 {
			b.WriteString(s[i:])
			return b.String()
		}
		start := i + idx
		valStart := start + len(key) + 1 // bỏ qua "key="
		b.WriteString(s[i:valStart])
		b.WriteString(mask)

		// Giá trị kết thúc ở dấu phân cách query hoặc khoảng trắng (trường hợp argv).
		end := valStart
		for end < len(s) && !strings.ContainsRune("&; \t\"'", rune(s[end])) {
			end++
		}
		i = end
	}
}

// indexParam tìm "key=" ở vị trí bắt đầu một tham số (đầu chuỗi, sau ? hoặc &).
// Chặn khớp nhầm với hậu tố của tham số khác, ví dụ "csrf_token=" khi tìm "token".
func indexParam(s, key string) int {
	needle := key + "="
	off := 0
	for {
		j := strings.Index(s[off:], needle)
		if j < 0 {
			return -1
		}
		pos := off + j
		if pos == 0 || strings.ContainsRune("?&; ", rune(s[pos-1])) {
			return pos
		}
		off = pos + len(needle)
	}
}

// Sanitize là hàm dùng chung cho log: che cả credential trong userinfo lẫn
// tham số query nhạy cảm. Đây là hàm nên gọi ở call site, không phải URL.
func Sanitize(raw string) string {
	return QueryParams(URL(raw))
}

// Secret che một secret, chỉ giữ độ dài để phân biệt "rỗng" với "sai".
// Không bao giờ lộ ký tự đầu/cuối — với secret ngắn, lộ vài ký tự đã là đáng kể.
func Secret(s string) string {
	if s == "" {
		return "(rỗng)"
	}
	return mask + " (" + strconv.Itoa(len(s)) + " byte)"
}
