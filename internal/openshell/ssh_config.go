package openshell

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ManagedSSHConfigPath returns ~/.config/dotdev/openshell/ssh_config.
func ManagedSSHConfigPath() (string, error) {
	dir, err := ConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "ssh_config"), nil
}

// UserSSHConfigPath returns ~/.ssh/config.
func UserSSHConfigPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, ".ssh", "config"), nil
}

// ParseSSHHostAlias extracts the first Host alias from an OpenSSH config block.
func ParseSSHHostAlias(block string) (string, error) {
	for _, line := range strings.Split(block, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		fields := strings.Fields(trimmed)
		if len(fields) >= 2 && strings.EqualFold(fields[0], "Host") {
			return fields[1], nil
		}
	}
	return "", errors.New("no Host entry found in OpenShell SSH config")
}

func sshBlockMarkers(workspace string) (begin, end string) {
	ws := strings.TrimSpace(workspace)
	return "# BEGIN dotdev:" + ws, "# END dotdev:" + ws
}

// UpsertSSHConfigBlock inserts or replaces the marker-delimited SSH config
// block for workspace in path, writing atomically with mode 0600.
func UpsertSSHConfigBlock(path, workspace, block string) error {
	ws := strings.TrimSpace(workspace)
	if ws == "" {
		return errors.New("workspace name is required")
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create directory %s: %w", dir, err)
	}
	existing := ""
	if data, err := os.ReadFile(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read %s: %w", path, err)
	} else if err == nil {
		existing = string(data)
	}

	begin, end := sshBlockMarkers(ws)
	cleaned := stripSSHBlock(existing, begin, end)

	entry := begin + "\n" + strings.TrimSpace(block) + "\n" + end + "\n"
	var out string
	if strings.TrimSpace(cleaned) == "" {
		out = entry
	} else {
		out = strings.TrimRight(cleaned, "\n") + "\n\n" + entry
	}
	return writeFileAtomic(path, []byte(out), 0o600)
}

// RemoveSSHConfigBlock removes the marker-delimited SSH config block for
// workspace from path if present. Missing files are treated as a no-op.
func RemoveSSHConfigBlock(path, workspace string) error {
	ws := strings.TrimSpace(workspace)
	if ws == "" {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("read %s: %w", path, err)
	}
	begin, end := sshBlockMarkers(ws)
	existing := string(data)
	cleaned := stripSSHBlock(existing, begin, end)
	if cleaned == existing {
		return nil
	}
	out := ""
	if strings.TrimSpace(cleaned) != "" {
		out = strings.TrimRight(cleaned, "\n") + "\n"
	}
	return writeFileAtomic(path, []byte(out), 0o600)
}

func stripSSHBlock(content, begin, end string) string {
	lines := strings.Split(content, "\n")
	out := make([]string, 0, len(lines))
	skip := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == begin {
			skip = true
			continue
		}
		if skip {
			if trimmed == end {
				skip = false
			}
			continue
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

// EnsureSSHInclude idempotently prepends `Include <managedPath>` at the top of
// userConfigPath so OpenSSH never scopes it inside a preceding Host block.
// It returns true when userConfigPath was created or modified.
func EnsureSSHInclude(userConfigPath, managedPath string) (bool, error) {
	includeLine := "Include " + managedPath
	var existing string
	perm := os.FileMode(0o600)
	if info, err := os.Stat(userConfigPath); err == nil {
		perm = info.Mode().Perm()
		data, readErr := os.ReadFile(userConfigPath)
		if readErr != nil {
			return false, fmt.Errorf("read %s: %w", userConfigPath, readErr)
		}
		existing = string(data)
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("stat %s: %w", userConfigPath, err)
	}

	home, _ := os.UserHomeDir()
	for _, line := range strings.Split(existing, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		fields := strings.Fields(trimmed)
		if len(fields) >= 2 && strings.EqualFold(fields[0], "Include") {
			target := strings.Trim(fields[1], `"`)
			if target == managedPath {
				return false, nil
			}
			if home != "" && strings.HasPrefix(target, "~/") && filepath.Join(home, target[2:]) == managedPath {
				return false, nil
			}
		}
	}

	dir := filepath.Dir(userConfigPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return false, fmt.Errorf("create SSH config directory %s: %w", dir, err)
	}

	var updated string
	if strings.TrimSpace(existing) == "" {
		updated = includeLine + "\n"
	} else {
		updated = includeLine + "\n\n" + existing
	}
	if err := writeFileAtomic(userConfigPath, []byte(updated), perm); err != nil {
		return false, err
	}
	return true, nil
}
