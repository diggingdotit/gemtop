package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gemtop/internal/fsutil"
)

// DefaultConfigPath returns the expanded default ~/.gemtop.json path.
func DefaultConfigPath() string {
	return ExpandHome("~/.gemtop.json")
}

// InitDefaultConfig writes the embedded DefaultConfigJSON to path (or ~/.gemtop.json
// when path is empty) with 0600 permissions using O_CREATE|O_EXCL|O_NOFOLLOW.
// It refuses to overwrite any existing file or symlink at the target path.
func InitDefaultConfig(path string) (string, error) {
	filePath := DefaultConfigPath()
	if strings.TrimSpace(path) != "" {
		filePath = ExpandHome(path)
	}

	content := strings.TrimSpace(DefaultConfigJSON) + "\n"
	if err := fsutil.WriteFileExclusive0600(filePath, []byte(content)); err != nil {
		if errors.Is(err, os.ErrExist) {
			return filePath, fmt.Errorf("config file already exists at %s (refusing to overwrite): %w", filePath, err)
		}
		return filePath, fmt.Errorf("failed to initialize config at %s: %w", filePath, err)
	}
	return filePath, nil
}

// SaveAppConfig serializes cfg into formatted JSON and writes it atomically to path
// (or DefaultConfigPath() when path is empty) with secure POSIX permissions 0600.
func SaveAppConfig(cfg AppConfig, path string) error {
	filePath := DefaultConfigPath()
	if strings.TrimSpace(path) != "" {
		filePath = ExpandHome(path)
	}

	// #nosec G117 -- SaveAppConfig intentionally persists local ~/.gemtop.json with strict 0600 owner-only permissions.
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to serialize app config: %w", err)
	}

	if err := fsutil.WriteFileAtomic0600(filePath, data); err != nil {
		return fmt.Errorf("failed to persist app config: %w", err)
	}
	return nil
}

// EnsureSecureConfigPermissions verifies and secures POSIX permissions on path
// (or DefaultConfigPath() when path is empty) during application shutdown.
// If the file exists and its permissions are wider than 0600 (owner read/write only),
// it locks down the file to 0600 via an os.OpenRoot-confined descriptor and prints a security log.
func EnsureSecureConfigPermissions(path string) error {
	filePath := DefaultConfigPath()
	if strings.TrimSpace(path) != "" {
		filePath = ExpandHome(path)
	}

	changed, prevPerm, err := fsutil.EnsureFilePermissions0600(filePath)
	if err != nil {
		return fmt.Errorf("failed to secure config permissions: %w", err)
	}
	if changed {
		fmt.Printf("🔒 Secured %s permissions to 0600 (was %04o)\n", filePath, prevPerm)
	}
	return nil
}

// ExpandHome expands leading tilde characters to the user's home directory.
func ExpandHome(path string) string {
	if strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, path[2:])
		}
	}
	return path
}

// ResolveStateFilePath returns the isolated session state file path for an instance.
func ResolveStateFilePath(cliStateFile string, port int) string {
	if cliStateFile != "" {
		return ExpandHome(cliStateFile)
	}
	if port > 0 && port != 8080 {
		return ExpandHome(fmt.Sprintf("~/.gemtop-state-%d.json", port))
	}
	return ExpandHome("~/.gemtop-state.json")
}
