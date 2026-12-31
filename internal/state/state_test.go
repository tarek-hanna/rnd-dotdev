package state

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoadFromMissingReturnsEmpty(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	reg, err := LoadFrom(path)
	if err != nil {
		t.Fatalf("LoadFrom() error = %v", err)
	}
	if reg.Version != 1 {
		t.Errorf("Version = %d, want 1", reg.Version)
	}
	if len(reg.Containers) != 0 {
		t.Errorf("expected empty Containers map, got %v", reg.Containers)
	}
}

func TestSaveAndLoadRoundTrip(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested", "dotdev")
	path := filepath.Join(dir, "state.json")

	reg, err := LoadFrom(path)
	if err != nil {
		t.Fatal(err)
	}
	err = reg.Upsert(Entry{
		Name:        "my-app",
		ContainerID: "abc123",
		Path:        "/Users/tarek/work/my-app",
		Status:      StatusRunning,
		Image:       "dotdev/my-app:latest",
		Network:     "dotdev-net-my-app",
		Ports:       []string{"127.0.0.1:3000:3000"},
	})
	if err != nil {
		t.Fatalf("Upsert() error = %v", err)
	}

	if err := reg.SaveTo(path); err != nil {
		t.Fatalf("SaveTo() error = %v", err)
	}

	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o700 {
		t.Errorf("dir perm = %o, want 700", info.Mode().Perm())
	}

	loaded, err := LoadFrom(path)
	if err != nil {
		t.Fatalf("LoadFrom() error = %v", err)
	}
	e, ok := loaded.Get("my-app")
	if !ok {
		t.Fatalf("expected my-app in loaded registry")
	}
	if e.ContainerID != "abc123" || e.Status != StatusRunning {
		t.Errorf("unexpected entry: %+v", e)
	}
}

func TestCheckNameUniqueAndUpsert(t *testing.T) {
	reg := newEmptyRegistry()
	if err := reg.Upsert(Entry{
		Name:   "api",
		Path:   "/work/api",
		Status: StatusInitialized,
	}); err != nil {
		t.Fatal(err)
	}

	first, _ := reg.Get("api")
	createdAt := first.CreatedAt
	time.Sleep(5 * time.Millisecond)

	// Same path is allowed and preserves CreatedAt.
	if err := reg.Upsert(Entry{
		Name:        "api",
		Path:        "/work/api/",
		ContainerID: "id-1",
		Status:      StatusRunning,
	}); err != nil {
		t.Fatalf("same-path Upsert() error = %v", err)
	}
	updated, _ := reg.Get("api")
	if !updated.CreatedAt.Equal(createdAt) {
		t.Errorf("CreatedAt changed: got %v, want %v", updated.CreatedAt, createdAt)
	}
	if !updated.UpdatedAt.After(createdAt) && !updated.UpdatedAt.Equal(createdAt) {
		t.Errorf("UpdatedAt did not advance: got %v, created %v", updated.UpdatedAt, createdAt)
	}

	// Different path must fail with actionable error.
	err := reg.CheckNameUnique("api", "/work/other-api")
	if err == nil {
		t.Fatal("expected uniqueness error for different path")
	}
	if !strings.Contains(err.Error(), "/work/api") || !strings.Contains(err.Error(), "--workspace") || !strings.Contains(err.Error(), "dotdev delete --workspace api") {
		t.Errorf("error message missing expected guidance: %v", err)
	}
}

func TestFindRemoveAndListSorted(t *testing.T) {
	reg := newEmptyRegistry()
	_ = reg.Upsert(Entry{Name: "zebra", Path: "/work/zebra", ContainerID: "z1", Status: StatusStopped})
	_ = reg.Upsert(Entry{Name: "alpha", Path: "/work/alpha", ContainerID: "a1", Status: StatusRunning})

	if e, ok := reg.FindByPath("/work/alpha/"); !ok || e.Name != "alpha" {
		t.Errorf("FindByPath() = (%+v, %v), want alpha", e, ok)
	}
	if e, ok := reg.FindByContainerID("z1"); !ok || e.Name != "zebra" {
		t.Errorf("FindByContainerID() = (%+v, %v), want zebra", e, ok)
	}
	if _, ok := reg.FindByContainerID(""); ok {
		t.Errorf("FindByContainerID(\"\") should return false")
	}

	list := reg.List()
	if len(list) != 2 || list[0].Name != "alpha" || list[1].Name != "zebra" {
		t.Errorf("List() not sorted: %+v", list)
	}

	reg.Remove("alpha")
	if _, ok := reg.Get("alpha"); ok {
		t.Errorf("alpha should have been removed")
	}
}
