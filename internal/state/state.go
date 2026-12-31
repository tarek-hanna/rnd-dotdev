package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"
)

const (
	StatusInitialized = "initialized"
	StatusRunning     = "running"
	StatusStopped     = "stopped"
	StatusMissing     = "missing"
)

// Entry represents a tracked dotdev container in the centralized registry.
type Entry struct {
	Name        string    `json:"name"`
	ContainerID string    `json:"container_id"`
	Path        string    `json:"path"`
	Status      string    `json:"status"`
	Image       string    `json:"image,omitempty"`
	Network     string    `json:"network,omitempty"`
	Ports       []string  `json:"ports,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// Registry is the JSON structure persisted at ~/.config/dotdev/state.json.
type Registry struct {
	Version    int               `json:"version"`
	Containers map[string]*Entry `json:"containers"`
}

func newEmptyRegistry() *Registry {
	return &Registry{
		Version:    1,
		Containers: map[string]*Entry{},
	}
}

// Path returns the default state file path: $HOME/.config/dotdev/state.json.
func Path() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, ".config", "dotdev", "state.json"), nil
}

// Load reads the registry from the default path.
func Load() (*Registry, error) {
	p, err := Path()
	if err != nil {
		return nil, err
	}
	return LoadFrom(p)
}

// LoadFrom reads the registry from filePath.
// If the file does not exist, an empty initialized Registry is returned with no error.
func LoadFrom(filePath string) (*Registry, error) {
	data, err := os.ReadFile(filePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return newEmptyRegistry(), nil
		}
		return nil, fmt.Errorf("read state file %s: %w", filePath, err)
	}

	reg := newEmptyRegistry()
	if err := json.Unmarshal(data, reg); err != nil {
		return nil, fmt.Errorf("parse state file %s: %w", filePath, err)
	}
	if reg.Version == 0 {
		reg.Version = 1
	}
	if reg.Containers == nil {
		reg.Containers = map[string]*Entry{}
	}
	return reg, nil
}

// Save writes the registry atomically to the default path.
func (r *Registry) Save() error {
	p, err := Path()
	if err != nil {
		return err
	}
	return r.SaveTo(p)
}

// SaveTo creates the parent directory with mode 0700 and writes JSON atomically via temp file + rename.
func (r *Registry) SaveTo(filePath string) error {
	dir := filepath.Dir(filePath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create state directory %s: %w", dir, err)
	}

	if r.Version == 0 {
		r.Version = 1
	}
	if r.Containers == nil {
		r.Containers = map[string]*Entry{}
	}

	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal state: %w", err)
	}
	data = append(data, '\n')

	tmp, err := os.CreateTemp(dir, ".state-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp state file: %w", err)
	}
	tmpName := tmp.Name()
	defer func() {
		if tmpName != "" {
			_ = os.Remove(tmpName)
		}
	}()

	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp state file: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp state file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp state file: %w", err)
	}
	if err := os.Rename(tmpName, filePath); err != nil {
		return fmt.Errorf("rename temp state file: %w", err)
	}
	tmpName = ""
	return nil
}

// CheckNameUnique returns nil if name does not exist or is already registered to the same cleaned path.
// Otherwise it returns an error identifying the conflicting path and suggesting remediation.
func (r *Registry) CheckNameUnique(name, absPath string) error {
	if r.Containers == nil {
		return nil
	}
	existing, ok := r.Containers[name]
	if !ok {
		return nil
	}
	if filepath.Clean(existing.Path) == filepath.Clean(absPath) {
		return nil
	}
	return fmt.Errorf(
		"container name %q is already registered to %s; pass --workspace <other> or run `dotdev delete --workspace %s`",
		name, existing.Path, name,
	)
}

// Upsert validates uniqueness, preserves CreatedAt when updating an existing entry,
// sets UpdatedAt to the current UTC time, and stores the entry in the registry.
func (r *Registry) Upsert(e Entry) error {
	if e.Name == "" {
		return fmt.Errorf("container name cannot be empty")
	}
	if e.Path != "" {
		e.Path = filepath.Clean(e.Path)
	}
	if err := r.CheckNameUnique(e.Name, e.Path); err != nil {
		return err
	}
	if r.Containers == nil {
		r.Containers = map[string]*Entry{}
	}

	now := time.Now().UTC()
	if existing, ok := r.Containers[e.Name]; ok && !existing.CreatedAt.IsZero() {
		e.CreatedAt = existing.CreatedAt
	} else if e.CreatedAt.IsZero() {
		e.CreatedAt = now
	}
	e.UpdatedAt = now

	copied := e
	r.Containers[e.Name] = &copied
	return nil
}

// Get returns the entry for name, if present.
func (r *Registry) Get(name string) (*Entry, bool) {
	if r.Containers == nil {
		return nil, false
	}
	e, ok := r.Containers[name]
	return e, ok
}

// FindByPath returns the first entry matching the cleaned absPath, if present.
func (r *Registry) FindByPath(absPath string) (*Entry, bool) {
	if r.Containers == nil {
		return nil, false
	}
	target := filepath.Clean(absPath)
	for _, e := range r.Containers {
		if filepath.Clean(e.Path) == target {
			return e, true
		}
	}
	return nil, false
}

// FindByContainerID returns the entry matching id, if present.
func (r *Registry) FindByContainerID(id string) (*Entry, bool) {
	if r.Containers == nil || id == "" {
		return nil, false
	}
	for _, e := range r.Containers {
		if e.ContainerID == id {
			return e, true
		}
	}
	return nil, false
}

// Remove deletes the entry with the given name from the registry.
func (r *Registry) Remove(name string) {
	if r.Containers == nil {
		return
	}
	delete(r.Containers, name)
}

// List returns all entries sorted by Name.
func (r *Registry) List() []*Entry {
	entries := make([]*Entry, 0, len(r.Containers))
	for _, e := range r.Containers {
		entries = append(entries, e)
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Name < entries[j].Name
	})
	return entries
}
