// Package fsutil provides TOCTOU-safe bounded regular-file reads and atomic 0600 writes.
package fsutil

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

func splitCleanPath(path string) (clean, dir, base string, err error) {
	if path == "" {
		return "", "", "", os.ErrNotExist
	}
	clean = filepath.Clean(path)
	dir = filepath.Dir(clean)
	base = filepath.Base(clean)
	if base == "" || base == "." || base == ".." || base == string(filepath.Separator) {
		return "", "", "", fmt.Errorf("invalid file path %q", clean)
	}
	return clean, dir, base, nil
}

func openUniqueTemp0600(root *os.Root) (*os.File, string, error) {
	var rnd [8]byte
	for range 8 {
		if _, err := rand.Read(rnd[:]); err != nil {
			return nil, "", fmt.Errorf("failed to generate random temp suffix: %w", err)
		}
		tmpBase := ".gemtop-" + hex.EncodeToString(rnd[:]) + ".tmp"
		f, err := root.OpenFile(tmpBase, os.O_RDWR|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0600)
		if err == nil {
			return f, tmpBase, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, "", fmt.Errorf("failed to create temp file: %w", err)
		}
	}
	return nil, "", errors.New("failed to create unique temp file after retries")
}

// WriteFileAtomic0600 creates parent directories with 0700 permissions if needed
// and writes data atomically to path inside an os.OpenRoot-confined directory
// using a 0600 temp file, fsync, and rename. Pre-existing non-regular targets
// (symlinks, directories, FIFOs, or device files) at path are rejected.
func WriteFileAtomic0600(path string, data []byte) error {
	clean, dir, base, err := splitCleanPath(path)
	if err != nil {
		return err
	}

	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("failed to create directory %s: %w", dir, err)
	}

	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("failed to open directory %s: %w", dir, err)
	}
	defer func() { _ = root.Close() }()

	if info, statErr := root.Lstat(base); statErr == nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("refusing to overwrite non-regular path %s", clean)
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return fmt.Errorf("failed to inspect target %s: %w", clean, statErr)
	}

	tmp, tmpBase, err := openUniqueTemp0600(root)
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = root.Remove(tmpBase)
		}
	}()

	if err := tmp.Chmod(0600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("failed to set 0600 permissions on temp file: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("failed to write temp file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("failed to sync temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("failed to close temp file: %w", err)
	}
	if err := root.Rename(tmpBase, base); err != nil {
		return fmt.Errorf("failed to atomically rename file %s: %w", clean, err)
	}
	committed = true
	return nil
}

// WriteFileExclusive0600 creates parent directories with 0700 permissions if needed
// and exclusively creates a new 0600 regular file at path inside an os.OpenRoot-confined
// directory using O_CREATE|O_EXCL|O_NOFOLLOW. If any file, symlink, directory, or FIFO
// already exists at path, it returns an error wrapping os.ErrExist without modifying it.
func WriteFileExclusive0600(path string, data []byte) error {
	clean, dir, base, err := splitCleanPath(path)
	if err != nil {
		return err
	}

	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("failed to create directory %s: %w", dir, err)
	}

	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("failed to open directory %s: %w", dir, err)
	}
	defer func() { _ = root.Close() }()

	f, err := root.OpenFile(base, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return fmt.Errorf("failed to create %s: %w", clean, err)
	}

	committed := false
	defer func() {
		if !committed {
			_ = root.Remove(base)
		}
	}()

	if err := f.Chmod(0600); err != nil {
		_ = f.Close()
		return fmt.Errorf("failed to set 0600 permissions on %s: %w", clean, err)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return fmt.Errorf("failed to write %s: %w", clean, err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("failed to sync %s: %w", clean, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("failed to close %s: %w", clean, err)
	}
	committed = true
	return nil
}

// OpenRegularReadOnly opens path strictly as a regular file confined via os.OpenRoot
// and O_NOFOLLOW, rejecting symlinks (including intra-directory relative symlinks),
// directories, FIFOs, and device files. Callers own the returned *os.File and must Close it.
func OpenRegularReadOnly(path string) (*os.File, os.FileInfo, error) {
	clean, dir, base, err := splitCleanPath(path)
	if err != nil {
		return nil, nil, err
	}

	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = root.Close() }()

	info, err := root.Lstat(base)
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("path %s is not a regular file", clean)
	}

	f, err := root.OpenFile(base, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, err
	}
	finfo, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	if !finfo.Mode().IsRegular() {
		_ = f.Close()
		return nil, nil, fmt.Errorf("path %s is not a regular file", clean)
	}

	return f, finfo, nil
}

// ReadBoundedRegularFile reads at most maxBytes from a regular file at path confined via os.OpenRoot.
func ReadBoundedRegularFile(path string, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		return nil, fmt.Errorf("maxBytes must be positive")
	}
	f, _, err := OpenRegularReadOnly(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("file %s exceeds %d byte limit", filepath.Clean(path), maxBytes)
	}
	return data, nil
}

// EnsureFilePermissions0600 verifies that a regular file at path has 0600 permissions,
// tightening wider permissions via its os.OpenRoot-confined file descriptor without following symlinks.
// If path does not exist, it returns (false, 0, nil).
func EnsureFilePermissions0600(path string) (changed bool, prev os.FileMode, err error) {
	f, finfo, err := OpenRegularReadOnly(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, 0, nil
		}
		return false, 0, err
	}
	defer func() { _ = f.Close() }()

	perm := finfo.Mode().Perm()
	if perm == 0600 {
		return false, perm, nil
	}
	if err := f.Chmod(0600); err != nil {
		return false, perm, err
	}
	return true, perm, nil
}

// OpenAppendRegular0600 creates parent directories with 0700 permissions if needed
// and opens or creates a regular file at path for owner-only 0600 appending inside
// an os.OpenRoot-confined directory using O_NOFOLLOW|O_NONBLOCK. Pre-existing
// non-regular targets (symlinks, directories, FIFOs, or device files) are rejected
// and existing regular files have their permissions tightened to 0600. Callers own
// the returned *os.File and must Close it.
func OpenAppendRegular0600(path string) (*os.File, error) {
	clean, dir, base, err := splitCleanPath(path)
	if err != nil {
		return nil, err
	}

	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, fmt.Errorf("failed to create directory %s: %w", dir, err)
	}

	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("failed to open directory %s: %w", dir, err)
	}
	defer func() { _ = root.Close() }()

	if info, statErr := root.Lstat(base); statErr == nil {
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("path %s is not a regular file", clean)
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return nil, fmt.Errorf("failed to inspect target %s: %w", clean, statErr)
	}

	f, err := root.OpenFile(base, os.O_CREATE|os.O_APPEND|os.O_WRONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return nil, fmt.Errorf("failed to open %s: %w", clean, err)
	}

	// Verify the opened file descriptor itself is a regular file (eliminates Lstat-to-OpenFile TOCTOU).
	finfo, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("failed to stat opened file %s: %w", clean, err)
	}
	if !finfo.Mode().IsRegular() {
		_ = f.Close()
		return nil, fmt.Errorf("path %s is not a regular file", clean)
	}

	if err := f.Chmod(0600); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("failed to enforce 0600 permissions on %s: %w", clean, err)
	}

	return f, nil
}
