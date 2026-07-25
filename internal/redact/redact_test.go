package redact

import "testing"

func TestURL_MasksCredentials(t *testing.T) {
	cases := []struct{ in, want string }{
		{"rtsp://admin:s3cret@10.0.0.5:554/stream", "rtsp://***:***@10.0.0.5:554/stream"},
		{"rtsp://admin@10.0.0.5:554/stream", "rtsp://***@10.0.0.5:554/stream"},
		{"rtsp://10.0.0.5:554/stream", "rtsp://10.0.0.5:554/stream"}, // không có credential
		{"", ""},
	}
	for _, c := range cases {
		if got := URL(c.in); got != c.want {
			t.Errorf("URL(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestURL_NeverLeaksPasswordEvenWhenUnparseable(t *testing.T) {
	// Bảo vệ quan trọng nhất: chuỗi hỏng KHÔNG được trả về nguyên trạng nếu
	// nó chứa credential — đó đúng là lỗi package này tồn tại để phòng.
	in := "rtsp://admin:s3cret@10.0.0.5:554/str eam\x7f"
	got := URL(in)
	if contains(got, "s3cret") {
		t.Errorf("URL(%q) làm lộ password: %q", in, got)
	}
}

func TestURL_LeavesPathAtSignAlone(t *testing.T) {
	in := "rtsp://10.0.0.5:554/stream@1"
	if got := URL(in); got != in {
		t.Errorf("URL(%q) = %q, dấu @ trong path không phải credential", in, got)
	}
}

func TestSecret_HidesValueKeepsLength(t *testing.T) {
	got := Secret("super-secret-value")
	if contains(got, "super") {
		t.Errorf("Secret làm lộ giá trị: %q", got)
	}
	if !contains(got, "18") {
		t.Errorf("Secret phải giữ độ dài để phân biệt rỗng với sai: %q", got)
	}
	if Secret("") != "(rỗng)" {
		t.Errorf("Secret(\"\") = %q", Secret(""))
	}
}

func TestQueryParams_MasksSignedUrlToken(t *testing.T) {
	// Đây là loại secret mà hệ thống này THỰC SỰ phát ra. Che userinfo mà bỏ qua
	// query nghĩa là hàm redact trông có vẻ hoạt động trong khi token vẫn vào log.
	cases := []struct{ in, mustNotContain string }{
		{"http://media:9996/get?path=cam-1&token=SUPERSECRET123", "SUPERSECRET123"},
		{"path=cam-1&start=2026-01-01T00:00:00Z&token=ABC.DEF.GHI", "ABC.DEF.GHI"},
		{"https://h/x?sig=deadbeef&access_token=zzz", "deadbeef"},
		{"https://h/x?sig=deadbeef&access_token=zzz", "zzz"},
	}
	for _, c := range cases {
		got := QueryParams(c.in)
		if contains(got, c.mustNotContain) {
			t.Errorf("QueryParams(%q) = %q — vẫn lộ %q", c.in, got, c.mustNotContain)
		}
	}
}

func TestQueryParams_KeepsNonSensitiveParams(t *testing.T) {
	// Che quá tay làm log vô dụng để chẩn đoán.
	got := QueryParams("http://media:9996/get?path=cam-1&duration=10&token=SECRET")
	for _, keep := range []string{"path=cam-1", "duration=10"} {
		if !contains(got, keep) {
			t.Errorf("QueryParams xoá mất %q cần cho chẩn đoán: %q", keep, got)
		}
	}
}

func TestQueryParams_DoesNotMatchParamSuffix(t *testing.T) {
	// "csrf_token=" không được khớp khi tìm "token".
	got := QueryParams("http://h/x?csrf_token=KEEPME")
	if !contains(got, "KEEPME") {
		t.Errorf("khớp nhầm hậu tố tham số: %q", got)
	}
}

func TestQueryParams_MasksEveryOccurrence(t *testing.T) {
	// argv của ffmpeg có thể chứa nhiều URL. Che mỗi URL đầu tiên là lộ phần còn lại.
	in := `ffmpeg -i "http://a/x?token=FIRST" -i "http://b/y?token=SECOND"`
	got := QueryParams(in)
	for _, leak := range []string{"FIRST", "SECOND"} {
		if contains(got, leak) {
			t.Errorf("QueryParams chỉ che lần xuất hiện đầu, lộ %q: %q", leak, got)
		}
	}
}

func TestSanitize_CoversBothCredentialAndToken(t *testing.T) {
	in := "rtsp://admin:s3cret@10.0.0.5:554/stream?token=TOK123"
	got := Sanitize(in)
	for _, leak := range []string{"s3cret", "TOK123"} {
		if contains(got, leak) {
			t.Errorf("Sanitize lộ %q: %q", leak, got)
		}
	}
}

func contains(haystack, needle string) bool {
	return len(needle) > 0 && len(haystack) >= len(needle) &&
		indexOf(haystack, needle) >= 0
}

func indexOf(h, n string) int {
	for i := 0; i+len(n) <= len(h); i++ {
		if h[i:i+len(n)] == n {
			return i
		}
	}
	return -1
}
