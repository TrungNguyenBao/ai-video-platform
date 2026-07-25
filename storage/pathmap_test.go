package storage

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func newTestMapper(t *testing.T) (*PathMapper, string) {
	t.Helper()
	root := t.TempDir()
	m, err := NewPathMapper(root, "/recordings")
	if err != nil {
		t.Fatalf("NewPathMapper: %v", err)
	}
	return m, m.HostRoot()
}

func TestToHost_MapsSegmentPath(t *testing.T) {
	m, root := newTestMapper(t)

	got, err := m.ToHost("/recordings/cam-001/2026-07-25_08-00-00.mp4")
	if err != nil {
		t.Fatalf("ToHost: %v", err)
	}
	want := filepath.Join(root, "cam-001", "2026-07-25_08-00-00.mp4")
	if got != want {
		t.Errorf("ToHost = %q, want %q", got, want)
	}
}

func TestToHost_AcceptsNonExistentFile(t *testing.T) {
	// Retention phải idempotent: xoá file đã biến mất vẫn là thành công.
	// ToHost do đó không được đòi file tồn tại.
	m, _ := newTestMapper(t)

	if _, err := m.ToHost("/recordings/cam-001/khong-ton-tai.mp4"); err != nil {
		t.Errorf("ToHost với file không tồn tại phải thành công, nhận %v", err)
	}
}

func TestToHost_RejectsStorageRootItself(t *testing.T) {
	// Trả về chính gốc lưu trữ với err==nil là lỗi nguy hiểm nhất của file này:
	// P6 retention gọi Delete() trên bất cứ thứ gì ToHost trả về, nên một row
	// file_path="/recordings" sẽ xoá sạch kho của cả 6 camera.
	m, _ := newTestMapper(t)

	for _, in := range []string{"/recordings", "/recordings/", "/recordings/."} {
		got, err := m.ToHost(in)
		if err == nil {
			t.Errorf("ToHost(%q) = %q, err=nil — phải bị từ chối, đây là gốc lưu trữ", in, got)
		}
		if !errors.Is(err, ErrOutsideRoot) {
			t.Errorf("ToHost(%q) err = %v, muốn ErrOutsideRoot để caller phân loại được", in, err)
		}
	}
}

func TestToHost_AncestorIsFile_ClassifiesAsOutsideRoot(t *testing.T) {
	// Row cũ trỏ tới đường dẫn mà tổ tiên nay đã là file (ENOTDIR).
	// Phải phân loại được, nếu không P6 retry vĩnh viễn trên row đó.
	m, root := newTestMapper(t)
	if err := os.WriteFile(filepath.Join(root, "seg.mp4"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := m.ToHost("/recordings/seg.mp4/con.mp4"); err != nil {
		t.Errorf("tổ tiên là file phải đi lên tiếp và thành công (nằm trong root), nhận %v", err)
	}
}

func TestToHost_RejectsNulByte(t *testing.T) {
	m, _ := newTestMapper(t)

	if _, err := m.ToHost("/recordings/seg\x00.mp4"); !errors.Is(err, ErrOutsideRoot) {
		t.Errorf("byte NUL phải bị chặn tường minh, nhận %v", err)
	}
}

func TestNewPathMapper_RejectsRootSlash(t *testing.T) {
	// containerRoot="/" khiến MỌI đường dẫn tuyệt đối được coi là trong kho.
	if _, err := NewPathMapper(t.TempDir(), "/"); err == nil {
		t.Error(`container root "/" phải bị từ chối`)
	}
}

func TestToHost_RejectsTraversal(t *testing.T) {
	m, _ := newTestMapper(t)

	cases := []string{
		"/recordings/../../etc/passwd",
		"/recordings/cam-001/../../../secret",
		"/etc/passwd",
		"/recordingsX/cam-001/seg.mp4", // tiền tố chuỗi trùng nhưng khác thư mục
		"relative/path.mp4",
		"",
	}
	for _, in := range cases {
		if _, err := m.ToHost(in); err == nil {
			t.Errorf("ToHost(%q) phải lỗi, nhưng thành công", in)
		}
	}
}

func TestToHost_TraversalResolvingBackInsideIsAllowed(t *testing.T) {
	// "/recordings/cam-001/../cam-002/seg.mp4" sau khi Clean vẫn nằm trong root.
	// Đây là hợp lệ — chặn nó sẽ là dương tính giả.
	m, root := newTestMapper(t)

	got, err := m.ToHost("/recordings/cam-001/../cam-002/seg.mp4")
	if err != nil {
		t.Fatalf("ToHost: %v", err)
	}
	want := filepath.Join(root, "cam-002", "seg.mp4")
	if got != want {
		t.Errorf("ToHost = %q, want %q", got, want)
	}
}

func TestToHost_RejectsSymlinkEscape(t *testing.T) {
	if runtime.GOOS == "windows" {
		// Tạo symlink trên Windows cần quyền đặc biệt hoặc Developer Mode.
		t.Skip("symlink cần quyền elevated trên Windows")
	}
	m, root := newTestMapper(t)
	outside := t.TempDir()

	link := filepath.Join(root, "escape")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatalf("Symlink: %v", err)
	}

	_, err := m.ToHost("/recordings/escape/secret.mp4")
	if !errors.Is(err, ErrOutsideRoot) {
		t.Errorf("symlink thoát ra ngoài phải bị chặn, nhận err=%v", err)
	}
}

func TestToContainer_RoundTrip(t *testing.T) {
	m, root := newTestMapper(t)

	hostPath := filepath.Join(root, "cam-001", "seg.mp4")
	container, err := m.ToContainer(hostPath)
	if err != nil {
		t.Fatalf("ToContainer: %v", err)
	}
	if container != "/recordings/cam-001/seg.mp4" {
		t.Errorf("ToContainer = %q", container)
	}

	back, err := m.ToHost(container)
	if err != nil {
		t.Fatalf("ToHost: %v", err)
	}
	if back != hostPath {
		t.Errorf("round-trip = %q, want %q", back, hostPath)
	}
}

func TestToContainer_RejectsOutsideRoot(t *testing.T) {
	m, _ := newTestMapper(t)
	outside := t.TempDir()

	if _, err := m.ToContainer(filepath.Join(outside, "seg.mp4")); !errors.Is(err, ErrOutsideRoot) {
		t.Errorf("đường dẫn ngoài root phải bị chặn, nhận %v", err)
	}
}

func TestNewPathMapper_RejectsMissingRoot(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "khong-ton-tai")
	if _, err := NewPathMapper(missing, "/recordings"); err == nil {
		t.Error("host root không tồn tại phải bị từ chối")
	}
}

func TestNewPathMapper_RejectsRelativeContainerRoot(t *testing.T) {
	if _, err := NewPathMapper(t.TempDir(), "recordings"); err == nil {
		t.Error("container root tương đối phải bị từ chối")
	}
}
