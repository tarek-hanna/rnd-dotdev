package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/spf13/cobra"

	"dotdev/internal/config"
	"dotdev/internal/docker"
	"dotdev/internal/lockfile"
	"dotdev/internal/state"
)

const (
	dockerMacDocsURL    = "https://docs.docker.com/desktop/setup/install/mac-install/"
	dockerEngineDocsURL = "https://docs.docker.com/engine/install/"
)

// exitError carries an explicit process exit code (used to propagate remote
// command exit codes from exec and shell without extra error formatting).
type exitError struct {
	code int
	err  error
}

func (e *exitError) Error() string {
	if e.err != nil {
		return e.err.Error()
	}
	return fmt.Sprintf("exit status %d", e.code)
}

func (e *exitError) Unwrap() error {
	return e.err
}

// Execute runs the root CLI command and returns the process exit code.
func Execute() int {
	cmd := newRootCmd()
	err := cmd.Execute()
	if err == nil {
		return 0
	}
	var ee *exitError
	if errors.As(err, &ee) {
		if ee.err != nil {
			fmt.Fprintf(os.Stderr, "error: %s\n", ee.err)
		}
		return ee.code
	}
	fmt.Fprintf(os.Stderr, "error: %s\n", err)
	return 1
}

func newRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:   "dotdev",
		Short: "Manage reproducible Docker-based dev machines",
		Long: `dotdev manages lightweight, reproducible Ubuntu development containers
using the Docker Engine API. Each initialized directory maps to a uniquely named
container mounted at /workspace and tracked in .dotdev.lock and
~/.config/dotdev/state.json.`,
		SilenceErrors: true,
		SilenceUsage:  true,
	}

	root.SetFlagErrorFunc(func(cmd *cobra.Command, err error) error {
		return &exitError{code: 2, err: err}
	})
	cobra.AddTemplateFunc("cmdNameWithAliases", func(c *cobra.Command) string {
		if len(c.Aliases) == 0 {
			return c.Name()
		}
		return c.Name() + "," + strings.Join(c.Aliases, ",")
	})
	root.SetUsageTemplate(strings.Replace(
		root.UsageTemplate(),
		"{{rpad .Name .NamePadding }}",
		"{{rpad (cmdNameWithAliases .) .NamePadding }}",
		1,
	))
	root.AddCommand(
		newVersionCmd(),
		newUpdateCmd(),
		newInitCmd(),
		newStartCmd(),
		newStopCmd(),
		newRestartCmd(),
		newRebuildCmd(),
		newExecCmd(),
		newShellCmd(),
		newDeleteCmd(),
		newLsCmd(),
		newOpenshellCmd(),
	)

	return root
}

func connectAndPing(ctx context.Context) (*docker.Client, error) {
	dcli, err := docker.NewClient()
	if err != nil {
		printDockerUnavailableHelp()
		return nil, fmt.Errorf("connect to Docker daemon: %w", err)
	}
	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := dcli.Ping(pingCtx); err != nil {
		_ = dcli.Close()
		return nil, err
	}
	return dcli, nil
}

func printDockerUnavailableHelp() {
	fmt.Fprintf(os.Stderr, "Docker does not appear to be running or installed.\n")
	fmt.Fprintf(os.Stderr, "Install or start Docker using the official documentation:\n")
	fmt.Fprintf(os.Stderr, "  macOS (Docker Desktop): %s\n", dockerMacDocsURL)
	fmt.Fprintf(os.Stderr, "  Docker Engine:          %s\n", dockerEngineDocsURL)
}

// errTargetNotFound indicates no matching container was found in state or Docker.
var errTargetNotFound = errors.New("container not found")

type target struct {
	Name        string
	ContainerID string
	RootPath    string
	Entry       *state.Entry
	Info        *container.InspectResponse
	StaleLock   bool
}

// resolveTarget locates a dotdev container following SPEC Section 5:
//  1. Explicit --name / -n (state registry, then Docker daemon fallback).
//  2. .dotdev.lock in cwd (container ID looked up in Docker and matched in state).
//  3. cwd matched against state registry paths (e.g. after `dotdev init`).
//  4. Otherwise returns an actionable error.
func resolveTarget(ctx context.Context, dcli *docker.Client, reg *state.Registry, nameFlag string) (*target, error) {
	if nameFlag != "" {
		name := config.SanitizeName(nameFlag)
		if name == "" {
			return nil, fmt.Errorf("invalid container name %q", nameFlag)
		}
		if entry, ok := reg.Get(name); ok {
			t := &target{
				Name:        entry.Name,
				ContainerID: entry.ContainerID,
				RootPath:    entry.Path,
				Entry:       entry,
			}
			if dcli != nil {
				if entry.ContainerID != "" {
					if info, err := dcli.InspectContainer(ctx, entry.ContainerID); err == nil {
						t.Info = &info
						t.ContainerID = info.ID
						if t.RootPath == "" && info.Config != nil {
							t.RootPath = info.Config.Labels[docker.LabelWorkdir]
						}
					} else if !docker.IsNotFound(err) {
						return nil, err
					}
				}
				if t.Info == nil {
					if info, err := dcli.FindContainerByName(ctx, name); err == nil {
						t.Info = &info
						t.ContainerID = info.ID
						if t.RootPath == "" && info.Config != nil {
							t.RootPath = info.Config.Labels[docker.LabelWorkdir]
						}
					} else if !docker.IsNotFound(err) {
						return nil, err
					}
				}
			}
			return t, nil
		}

		if dcli != nil {
			info, err := dcli.FindContainerByName(ctx, name)
			if err == nil {
				rootPath := ""
				if info.Config != nil {
					rootPath = info.Config.Labels[docker.LabelWorkdir]
				}
				entry, _ := reg.FindByContainerID(info.ID)
				return &target{
					Name:        name,
					ContainerID: info.ID,
					RootPath:    rootPath,
					Entry:       entry,
					Info:        &info,
				}, nil
			}
			if !docker.IsNotFound(err) {
				return nil, err
			}
		}

		return nil, fmt.Errorf("%w: no container named %q found in state or Docker", errTargetNotFound, name)
	}

	cwd, err := absWD()
	if err != nil {
		return nil, err
	}

	if id, err := lockfile.Read(cwd); err == nil && id != "" {
		entry, _ := reg.FindByContainerID(id)
		t := &target{
			ContainerID: id,
			RootPath:    cwd,
			Entry:       entry,
		}
		if entry != nil {
			t.Name = entry.Name
			if entry.Path != "" {
				t.RootPath = entry.Path
			}
		}
		if dcli != nil {
			info, err := dcli.InspectContainer(ctx, id)
			if err == nil {
				t.Info = &info
				t.ContainerID = info.ID
				if t.Name == "" && info.Config != nil {
					t.Name = info.Config.Labels[docker.LabelName]
				}
				if t.RootPath == "" && info.Config != nil {
					t.RootPath = info.Config.Labels[docker.LabelWorkdir]
				}
			} else if docker.IsNotFound(err) {
				t.StaleLock = true
			} else {
				return nil, err
			}
		}
		if t.Name == "" {
			t.Name = config.DeriveName(cwd)
		}
		return t, nil
	}

	if entry, ok := reg.FindByPath(cwd); ok {
		t := &target{
			Name:        entry.Name,
			ContainerID: entry.ContainerID,
			RootPath:    entry.Path,
			Entry:       entry,
		}
		if dcli != nil && entry.ContainerID != "" {
			info, err := dcli.InspectContainer(ctx, entry.ContainerID)
			if err == nil {
				t.Info = &info
				t.ContainerID = info.ID
			} else if docker.IsNotFound(err) {
				t.StaleLock = true
			} else {
				return nil, err
			}
		}
		return t, nil
	}

	return nil, fmt.Errorf("%w: no container found for %s and no --name/-n provided.\nRun `dotdev init && dotdev start` here, or pass --name <container>", errTargetNotFound, cwd)
}

func requireLiveContainer(t *target) error {
	if t.Info != nil {
		return nil
	}
	if t.StaleLock {
		return fmt.Errorf("container %q (%s) no longer exists in Docker (stale .dotdev.lock).\nRun `dotdev start` to recreate it or `dotdev delete` to clean up", t.Name, shortID(t.ContainerID))
	}
	if t.ContainerID == "" {
		return fmt.Errorf("container %q is initialized but not yet started.\nRun `dotdev start` first", t.Name)
	}
	return fmt.Errorf("container %q (%s) not found in Docker.\nRun `dotdev start` to recreate it or `dotdev delete` to clean up", t.Name, shortID(t.ContainerID))
}

func absWD() (string, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("get working directory: %w", err)
	}
	abs, err := filepath.Abs(cwd)
	if err != nil {
		return "", fmt.Errorf("resolve absolute path: %w", err)
	}
	return abs, nil
}

func shortID(id string) string {
	if id == "" {
		return "-"
	}
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

func isRunning(info *container.InspectResponse) bool {
	return info != nil && info.State != nil && info.State.Running
}
