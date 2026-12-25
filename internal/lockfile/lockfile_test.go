package lockfile

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLockfileLifecycle(t *testing.T) {
	dir := t.TempDir()

	if Exists(dir) {
		t.Fatal("expected lockfile not to exist")
	}

	id, err := Read(dir)
	if err != nil || id != "" {
		t.Fatalf("Read() missing = (%q, %v), want (\"\", nil)", id, err)
	}

	if err := CreateEmpty(dir); err != nil {
		t.Fatalf("CreateEmpty() error = %v", err)
	}
	if !Exists(dir) {
		t.Fatal("expected lockfile to exist after CreateEmpty")
	}

	if err := Write(dir, "  abc123def456  "); err != nil {
		t.Fatalf("Write() error = %v", err)
	}

	// CreateEmpty must not overwrite existing content.
	if err := CreateEmpty(dir); err != nil {
		t.Fatalf("CreateEmpty() on existing error = %v", err)
	}

	id, err = Read(dir)
	if err != nil || id != "abc123def456" {
		t.Fatalf("Read() = (%q, %v), want (abc123def456, nil)", id, err)
	}

	if err := Remove(dir); err != nil {
		t.Fatalf("Remove() error = %v", err)
	}
	if Exists(dir) {
		t.Fatal("expected lockfile to be removed")
	}
	if err := Remove(dir); err != nil {
		t.Fatalf("Remove() on absent error = %v", err)
	}
}

func TestEnsureGitignore(t *testing.T) {
	dir := t.TempDir()
	giPath := filepath.Join(dir, ".gitignore")

	// Creates .gitignore when missing.
	if err := EnsureGitignore(dir, FileName, ".env", ".env"); err != nil {
		t.Fatalf("EnsureGitignore() error = %v", err)
	}
	got, err := os.ReadFile(giPath)
	if err != nil {
		t.Fatal(err)
	}
	want := ".dotdev.lock\n.env\n"
	if string(got) != want {
		t.Errorf(".gitignore = %q, want %q", string(got), want)
	}

	// Does not duplicate existing entries.
	if err := EnsureGitignore(dir, FileName, ".env"); err != nil {
		t.Fatalf("second EnsureGitignore() error = %v", err)
	}
	got, _ = os.ReadFile(giPath)
	if string(got) != want {
		t.Errorf(".gitignore duplicated: %q, want %q", string(got), want)
	}

	// Appends cleanly when existing file lacks trailing newline.
	if err := os.WriteFile(giPath, []byte("node_modules/"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := EnsureGitignore(dir, FileName, ".env"); err != nil {
		t.Fatalf("EnsureGitignore() append error = %v", err)
	}
	got, _ = os.ReadFile(giPath)
	want = "node_modules/\n.dotdev.lock\n.env\n"
	if string(got) != want {
		t.Errorf(".gitignore append = %q, want %q", string(got), want)
	}
}
