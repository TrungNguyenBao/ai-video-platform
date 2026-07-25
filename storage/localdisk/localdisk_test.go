package localdisk

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/ai-retail/ai-video-platform/storage"
)

func newTestBackend(t *testing.T) (*Backend, string) {
	t.Helper()
	root := t.TempDir()
	m, err := storage.NewPathMapper(root, "/media")
	if err != nil {
		t.Fatal(err)
	}
	return New(m), m.HostRoot()
}

func writeFile(t *testing.T, root, rel string, data []byte) string {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestStat(t *testing.T) {
	b, root := newTestBackend(t)
	writeFile(t, root, "recordings/mp_cam-1/seg.mp4", []byte("0123456789"))

	fi, err := b.Stat(context.Background(), "/media/recordings/mp_cam-1/seg.mp4")
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if fi.Size != 10 {
		t.Errorf("Size = %d, want 10", fi.Size)
	}
	if fi.ModTime.Location() != nil && fi.ModTime.UTC() != fi.ModTime {
		t.Error("ModTime phải ở UTC")
	}
}

func TestDelete_RemovesFile(t *testing.T) {
	b, root := newTestBackend(t)
	p := writeFile(t, root, "recordings/mp_cam-1/seg.mp4", []byte("x"))

	if err := b.Delete(context.Background(), "/media/recordings/mp_cam-1/seg.mp4"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
		t.Error("file vẫn còn sau Delete")
	}
}

func TestDelete_IsIdempotent(t *testing.T) {
	// Retention (P6) dựa hoàn toàn vào tính chất này: một file đã bị xoá tay
	// trước đó không được biến thành lỗi vĩnh viễn khiến job retry mãi.
	b, root := newTestBackend(t)
	writeFile(t, root, "recordings/mp_cam-1/seg.mp4", []byte("x"))
	ctx := context.Background()

	for i := 0; i < 3; i++ {
		if err := b.Delete(ctx, "/media/recordings/mp_cam-1/seg.mp4"); err != nil {
			t.Errorf("Delete lần %d = %v, phải nil", i+1, err)
		}
	}
	if err := b.Delete(ctx, "/media/recordings/chua-bao-gio-ton-tai.mp4"); err != nil {
		t.Errorf("Delete file chưa từng tồn tại = %v, phải nil", err)
	}
}

func TestDelete_RefusesPathOutsideRoot(t *testing.T) {
	// Lớp chặn cuối cùng giữa một row DB hỏng và việc xoá file ngoài kho.
	b, _ := newTestBackend(t)
	ctx := context.Background()

	for _, key := range []string{
		"/media/../../etc/passwd",
		"/etc/passwd",
		"/media", // chính gốc lưu trữ
	} {
		if err := b.Delete(ctx, key); err == nil {
			t.Errorf("Delete(%q) trả nil — phải từ chối", key)
		}
	}
}

func TestDelete_CleansEmptyParentButNotRoot(t *testing.T) {
	b, root := newTestBackend(t)
	writeFile(t, root, "recordings/mp_cam-1/seg.mp4", []byte("x"))

	if err := b.Delete(context.Background(), "/media/recordings/mp_cam-1/seg.mp4"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "recordings", "mp_cam-1")); !errors.Is(err, os.ErrNotExist) {
		t.Error("thư mục camera rỗng chưa được dọn")
	}
	if _, err := os.Stat(root); err != nil {
		t.Errorf("gốc lưu trữ bị xoá: %v", err)
	}
}

func TestDelete_KeepsParentWithOtherFiles(t *testing.T) {
	b, root := newTestBackend(t)
	writeFile(t, root, "recordings/mp_cam-1/a.mp4", []byte("x"))
	keep := writeFile(t, root, "recordings/mp_cam-1/b.mp4", []byte("y"))

	if err := b.Delete(context.Background(), "/media/recordings/mp_cam-1/a.mp4"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Errorf("file còn lại bị ảnh hưởng: %v", err)
	}
}

func TestPath_RejectsTraversal(t *testing.T) {
	b, _ := newTestBackend(t)
	if _, err := b.Path("/media/../etc/passwd"); err == nil {
		t.Error("Path traversal được chấp nhận")
	}
}
