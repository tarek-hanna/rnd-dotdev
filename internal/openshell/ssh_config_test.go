package openshell

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseSSHHostAlias(t *testing.T) {
	sample := `# comment
Host openshell-dotdev-rnd-dotdev.default
    User sandbox
    ControlMaster no
`
	got, err := ParseSSHHostAlias(sample)
	if err != nil {
		t.Fatalf("ParseSSHHostAlias failed: %v", err)
	}
	if got != "openshell-dotdev-rnd-dotdev.default" {
		t.Fatalf("got %q, want openshell-dotdev-rnd-dotdev.default", got)
	}

	if _, err := ParseSSHHostAlias("# no host here\nUser sandbox\n"); err == nil {
		t.Fatal("expected error when no Host line is present")
	}
}

func TestUpsertAndRemoveSSHConfigBlock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "openshell", "ssh_config")

	blockA := "Host openshell-dotdev-a.default\n    User sandbox"
	blockB := "Host openshell-dotdev-b.default\n    User sandbox"
	blockA2 := "Host openshell-dotdev-a.default\n    User sandbox\n    LogLevel ERROR"

	if err := UpsertSSHConfigBlock(path, "ws-a", blockA); err != nil {
		t.Fatalf("Upsert ws-a: %v", err)
	}
	if err := UpsertSSHConfigBlock(path, "ws-b", blockB); err != nil {
		t.Fatalf("Upsert ws-b: %v", err)
	}
	if err := UpsertSSHConfigBlock(path, "ws-a", blockA2); err != nil {
		t.Fatalf("Update ws-a: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	content := string(data)
	if strings.Count(content, "# BEGIN dotdev:ws-a") != 1 {
		t.Fatalf("expected single ws-a block, got:\n%s", content)
	}
	if !strings.Contains(content, "LogLevel ERROR") {
		t.Fatalf("expected updated ws-a content, got:\n%s", content)
	}
	if !strings.Contains(content, "# BEGIN dotdev:ws-b") {
		t.Fatalf("expected ws-b block to remain, got:\n%s", content)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("perm = %o, want 0600", perm)
	}

	if err := RemoveSSHConfigBlock(path, "ws-a"); err != nil {
		t.Fatalf("Remove ws-a: %v", err)
	}
	data, err = os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile after remove: %v", err)
	}
	if strings.Contains(string(data), "ws-a") {
		t.Fatalf("expected ws-a removed, got:\n%s", string(data))
	}
	if !strings.Contains(string(data), "ws-b") {
		t.Fatalf("expected ws-b preserved, got:\n%s", string(data))
	}

	// Missing file is a no-op.
	if err := RemoveSSHConfigBlock(filepath.Join(t.TempDir(), "missing"), "ws-a"); err != nil {
		t.Fatalf("expected no-op on missing file, got: %v", err)
	}
}

func TestEnsureSSHInclude(t *testing.T) {
	dir := t.TempDir()
	userCfg := filepath.Join(dir, ".ssh", "config")
	managed := filepath.Join(dir, ".config", "dotdev", "openshell", "ssh_config")

	// Missing file creates it with 0600.
	changed, err := EnsureSSHInclude(userCfg, managed)
	if err != nil {
		t.Fatalf("EnsureSSHInclude (create): %v", err)
	}
	if !changed {
		t.Fatal("expected changed=true when creating config")
	}

	// Idempotent second call.
	changed, err = EnsureSSHInclude(userCfg, managed)
	if err != nil {
		t.Fatalf("EnsureSSHInclude (idempotent): %v", err)
	}
	if changed {
		t.Fatal("expected changed=false on second call")
	}

	// Existing file with Host * gets Include prepended at the very top.
	existing := "Host example\n    HostName example.com\n"
	if err := os.WriteFile(userCfg, []byte(existing), 0o600); err != nil {
		t.Fatalf("WriteFile existing: %v", err)
	}
	changed, err = EnsureSSHInclude(userCfg, managed)
	if err != nil {
		t.Fatalf("EnsureSSHInclude (prepend): %v", err)
	}
	if !changed {
		t.Fatal("expected changed=true when prepending Include")
	}
	data, err := os.ReadFile(userCfg)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	got := string(data)
	if !strings.HasPrefix(got, "Include "+managed+"\n") {
		t.Fatalf("expected Include at top of file, got:\n%s", got)
	}
	if !strings.Contains(got, existing) {
		t.Fatalf("expected existing Host block preserved, got:\n%s", got)
	}
}

func TestEnsureSSHIncludeSpacesSymlinkAndScopedHost(t *testing.T) {
	dir := t.TempDir()

	// 1. Paths with spaces are quoted and recognized idempotently.
	spacedDir := filepath.Join(dir, "My Home", ".config", "dotdev", "openshell")
	spacedManaged := filepath.Join(spacedDir, "ssh_config")
	userCfg := filepath.Join(dir, ".ssh", "config")

	changed, err := EnsureSSHInclude(userCfg, spacedManaged)
	if err != nil {
		t.Fatalf("EnsureSSHInclude (spaces): %v", err)
	}
	if !changed {
		t.Fatal("expected changed=true for spaced path")
	}
	data, err := os.ReadFile(userCfg)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	wantLine := `Include "` + spacedManaged + `"`
	if !strings.HasPrefix(string(data), wantLine+"\n") {
		t.Fatalf("expected quoted Include %q, got:\n%s", wantLine, string(data))
	}
	changed, err = EnsureSSHInclude(userCfg, spacedManaged)
	if err != nil {
		t.Fatalf("EnsureSSHInclude (spaces idempotent): %v", err)
	}
	if changed {
		t.Fatal("expected changed=false on second call with spaced path")
	}

	// 2. Include scoped inside a Host block does NOT count as global.
	scopedCfg := filepath.Join(dir, ".ssh", "scoped_config")
	scopedContent := "Host example\n    Include " + spacedManaged + "\n"
	if err := os.WriteFile(scopedCfg, []byte(scopedContent), 0o600); err != nil {
		t.Fatalf("WriteFile scoped: %v", err)
	}
	changed, err = EnsureSSHInclude(scopedCfg, spacedManaged)
	if err != nil {
		t.Fatalf("EnsureSSHInclude (scoped): %v", err)
	}
	if !changed {
		t.Fatal("expected changed=true when existing Include is inside a Host block")
	}
	data, err = os.ReadFile(scopedCfg)
	if err != nil {
		t.Fatalf("ReadFile scoped: %v", err)
	}
	if !strings.HasPrefix(string(data), wantLine+"\n") {
		t.Fatalf("expected global Include prepended, got:\n%s", string(data))
	}

	// 3. Symlinked ~/.ssh/config preserves the symlink and updates the target.
	realTarget := filepath.Join(dir, "dotfiles", "ssh_config")
	if err := os.MkdirAll(filepath.Dir(realTarget), 0o700); err != nil {
		t.Fatalf("MkdirAll dotfiles: %v", err)
	}
	if err := os.WriteFile(realTarget, []byte("Host foo\n    HostName foo.example\n"), 0o600); err != nil {
		t.Fatalf("WriteFile dotfiles target: %v", err)
	}
	symlinkCfg := filepath.Join(dir, ".ssh", "symlink_config")
	if err := os.Symlink(realTarget, symlinkCfg); err != nil {
		t.Fatalf("Symlink: %v", err)
	}
	changed, err = EnsureSSHInclude(symlinkCfg, spacedManaged)
	if err != nil {
		t.Fatalf("EnsureSSHInclude (symlink): %v", err)
	}
	if !changed {
		t.Fatal("expected changed=true for symlinked config")
	}
	linfo, err := os.Lstat(symlinkCfg)
	if err != nil {
		t.Fatalf("Lstat symlink: %v", err)
	}
	if linfo.Mode()&os.ModeSymlink == 0 {
		t.Fatal("expected ~/.ssh/config symlink to be preserved")
	}
	targetData, err := os.ReadFile(realTarget)
	if err != nil {
		t.Fatalf("ReadFile target: %v", err)
	}
	if !strings.HasPrefix(string(targetData), wantLine+"\n") {
		t.Fatalf("expected symlink target updated, got:\n%s", string(targetData))
	}
}
