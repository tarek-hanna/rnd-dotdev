package lockfile

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const FileName = ".dotdev.lock"

// FilePath returns the path to .dotdev.lock inside rootDir.
func FilePath(rootDir string) string {
	return filepath.Join(rootDir, FileName)
}

// Exists reports whether .dotdev.lock exists in rootDir.
func Exists(rootDir string) bool {
	_, err := os.Stat(FilePath(rootDir))
	return err == nil
}

// Read returns the trimmed container ID stored in .dotdev.lock.
// It returns an empty string and nil error if the file is empty or missing.
func Read(rootDir string) (string, error) {
	path := FilePath(rootDir)
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", fmt.Errorf("read %s: %w", path, err)
	}
	return strings.TrimSpace(string(data)), nil
}

// CreateEmpty creates an empty .dotdev.lock in rootDir only if it does not already exist.
func CreateEmpty(rootDir string) error {
	path := FilePath(rootDir)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return nil
		}
		return fmt.Errorf("create %s: %w", path, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close %s: %w", path, err)
	}
	return nil
}

// Write writes containerID (with trailing newline) atomically to .dotdev.lock.
func Write(rootDir, containerID string) error {
	path := FilePath(rootDir)
	content := strings.TrimSpace(containerID) + "\n"
	return writeAtomic(path, []byte(content), 0o644)
}

// Remove deletes .dotdev.lock from rootDir, returning nil if it is already absent.
func Remove(rootDir string) error {
	path := FilePath(rootDir)
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove %s: %w", path, err)
	}
	return nil
}

// EnsureGitignore ensures each entry is listed on its own line in <rootDir>/.gitignore
// without duplicating existing entries. Creates .gitignore if missing.
func EnsureGitignore(rootDir string, entries ...string) error {
	path := filepath.Join(rootDir, ".gitignore")
	existingData, err := os.ReadFile(path)
	fileExisted := true
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("read %s: %w", path, err)
		}
		fileExisted = false
	}

	present := make(map[string]bool)
	for _, line := range strings.Split(string(existingData), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			present[trimmed] = true
		}
	}

	var toAdd []string
	for _, entry := range entries {
		trimmed := strings.TrimSpace(entry)
		if trimmed == "" || present[trimmed] {
			continue
		}
		present[trimmed] = true
		toAdd = append(toAdd, trimmed)
	}

	if fileExisted && len(toAdd) == 0 {
		return nil
	}

	var b strings.Builder
	b.Write(existingData)
	if len(existingData) > 0 && existingData[len(existingData)-1] != '\n' {
		b.WriteByte('\n')
	}
	for _, entry := range toAdd {
		b.WriteString(entry)
		b.WriteByte('\n')
	}

	return writeAtomic(path, []byte(b.String()), 0o644)
}

func writeAtomic(filePath string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(filePath)
	tmp, err := os.CreateTemp(dir, ".dotdev-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp file for %s: %w", filePath, err)
	}
	tmpName := tmp.Name()
	defer func() {
		if tmpName != "" {
			_ = os.Remove(tmpName)
		}
	}()

	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp file for %s: %w", filePath, err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp file for %s: %w", filePath, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp file for %s: %w", filePath, err)
	}
	if err := os.Rename(tmpName, filePath); err != nil {
		return fmt.Errorf("rename temp file to %s: %w", filePath, err)
	}
	tmpName = ""
	return nil
}
