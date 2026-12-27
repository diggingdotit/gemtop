package fsutil

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestWriteFileAtomic0600CreatesOverwritesAndRejectsSymlinkDest(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "nested", "state.json")

	if err := WriteFileAtomic0600(target, []byte(`{"v":1}`)); err != nil {
		t.Fatalf("WriteFileAtomic0600 initial failed: %v", err)
	}

	dirInfo, err := os.Stat(filepath.Dir(target))
	if err != nil {
		t.Fatalf("stat dir: %v", err)
	}
	if perm := dirInfo.Mode().Perm(); perm != 0700 {
		t.Errorf("dir perm = %04o; want 0700", perm)
	}

	info, err := os.Stat(target)
	if err != nil {
		t.Fatalf("stat target: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0600 {
		t.Errorf("file perm = %04o; want 0600", perm)
	}

	if err := WriteFileAtomic0600(target, []byte(`{"v":2}`)); err != nil {
		t.Fatalf("WriteFileAtomic0600 overwrite failed: %v", err)
	}
	got, err := ReadBoundedRegularFile(target, 1024)
	if err != nil {
		t.Fatalf("ReadBoundedRegularFile failed: %v", err)
	}
	if string(got) != `{"v":2}` {
		t.Fatalf("got %q; want %q", got, `{"v":2}`)
	}

	// Refuses to overwrite a symlink destination and leaves no stray .tmp files.
	linkDest := filepath.Join(filepath.Dir(target), "symlink-state.json")
	if err := os.Symlink("state.json", linkDest); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if err := WriteFileAtomic0600(linkDest, []byte(`{"v":99}`)); err == nil {
		t.Fatal("expected WriteFileAtomic0600 to reject pre-existing symlink destination")
	}

	entries, err := os.ReadDir(filepath.Dir(target))
	if err != nil {
		t.Fatalf("ReadDir failed: %v", err)
	}
	for _, ent := range entries {
		if strings.HasSuffix(ent.Name(), ".tmp") {
			t.Fatalf("unexpected stray temp file %q left after write/rejection", ent.Name())
		}
	}
}

func TestReadBoundedRegularFileEnforcesCapAndRejectsSpecialFiles(t *testing.T) {
	dir := t.TempDir()

	// Exact cap succeeds; maxBytes+1 fails.
	regular := filepath.Join(dir, "data.txt")
	if err := os.WriteFile(regular, []byte("12345"), 0600); err != nil {
		t.Fatalf("write regular: %v", err)
	}
	got, err := ReadBoundedRegularFile(regular, 5)
	if err != nil || !bytes.Equal(got, []byte("12345")) {
		t.Fatalf("ReadBoundedRegularFile exact cap got (%q, %v); want (12345, nil)", got, err)
	}
	if _, err := ReadBoundedRegularFile(regular, 4); err == nil || !strings.Contains(err.Error(), "exceeds 4 byte limit") {
		t.Fatalf("expected size-limit error, got %v", err)
	}

	// Intra-root relative symlink rejected by both ReadBoundedRegularFile and OpenRegularReadOnly.
	relLink := filepath.Join(dir, "rel-link.txt")
	if err := os.Symlink("data.txt", relLink); err != nil {
		t.Fatalf("relative symlink: %v", err)
	}
	if _, err := ReadBoundedRegularFile(relLink, 1024); err == nil {
		t.Fatal("expected intra-root relative symlink rejection, got nil")
	}
	if f, _, err := OpenRegularReadOnly(relLink); err == nil {
		_ = f.Close()
		t.Fatal("expected OpenRegularReadOnly to reject intra-root relative symlink")
	}

	// Directory rejected.
	subDir := filepath.Join(dir, "subdir")
	if err := os.Mkdir(subDir, 0700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if _, err := ReadBoundedRegularFile(subDir, 1024); err == nil {
		t.Fatal("expected directory rejection, got nil")
	}

	// FIFO rejected without blocking.
	fifo := filepath.Join(dir, "pipe.fifo")
	if err := syscall.Mkfifo(fifo, 0600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}
	if _, err := ReadBoundedRegularFile(fifo, 1024); err == nil {
		t.Fatal("expected FIFO rejection, got nil")
	}

	// Missing file returns os.ErrNotExist.
	if _, err := ReadBoundedRegularFile(filepath.Join(dir, "missing.txt"), 1024); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected os.ErrNotExist, got %v", err)
	}
}

func TestEnsureFilePermissions0600(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "absent.json")
	changed, _, err := EnsureFilePermissions0600(missing)
	if err != nil || changed {
		t.Fatalf("absent file got (%v, %v); want (false, nil)", changed, err)
	}

	wide := filepath.Join(dir, "wide.json")
	if err := os.WriteFile(wide, []byte("{}"), 0644); err != nil {
		t.Fatalf("write wide file: %v", err)
	}
	changed, prev, err := EnsureFilePermissions0600(wide)
	if err != nil {
		t.Fatalf("EnsureFilePermissions0600 error: %v", err)
	}
	if !changed || prev != 0644 {
		t.Fatalf("got changed=%v prev=%04o; want changed=true prev=0644", changed, prev)
	}
	info, err := os.Stat(wide)
	if err != nil {
		t.Fatalf("stat wide after chmod: %v", err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("perm after tighten = %04o; want 0600", info.Mode().Perm())
	}

	// Intra-root relative symlink must be rejected rather than chmodding the target.
	linkPath := filepath.Join(dir, "link.json")
	if err := os.Symlink("wide.json", linkPath); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if _, _, err := EnsureFilePermissions0600(linkPath); err == nil {
		t.Fatal("expected symlink rejection from EnsureFilePermissions0600")
	}
}

func TestWriteFileExclusive0600(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "sub", "gemtop.json")

	want := []byte(`{"port":8080}` + "\n")
	if err := WriteFileExclusive0600(target, want); err != nil {
		t.Fatalf("WriteFileExclusive0600 first write: %v", err)
	}

	info, err := os.Stat(target)
	if err != nil {
		t.Fatalf("stat target: %v", err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("perm = %04o; want 0600", info.Mode().Perm())
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read target: %v", err)
	}
	if string(got) != string(want) {
		t.Fatalf("contents = %q; want %q", got, want)
	}

	// Second call must fail with os.ErrExist and preserve original content.
	err = WriteFileExclusive0600(target, []byte(`{"port":9999}`))
	if !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected os.ErrExist on existing file, got %v", err)
	}
	gotAfter, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read target after second call: %v", err)
	}
	if string(gotAfter) != string(want) {
		t.Fatalf("existing file was modified: got %q; want %q", gotAfter, want)
	}

	// Pre-existing symlink must also be rejected with os.ErrExist.
	linkPath := filepath.Join(dir, "sub", "link.json")
	if err := os.Symlink("gemtop.json", linkPath); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if err := WriteFileExclusive0600(linkPath, []byte(`{}`)); !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected os.ErrExist on symlink target, got %v", err)
	}
}
