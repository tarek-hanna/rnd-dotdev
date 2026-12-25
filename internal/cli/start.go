package cli

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"dotdev/internal/config"
	"dotdev/internal/docker"
	"dotdev/internal/dockerfile"
	"dotdev/internal/lockfile"
	"dotdev/internal/state"
)

type startOptions struct {
	nameFlag string
	ports    []string
	volumes  []string
	envVars  []string
	rebuild  bool
	verbose  bool
}

func newStartCmd() *cobra.Command {
	var opts startOptions

	cmd := &cobra.Command{
		Use:   "start",
		Short: "Build (if needed) and start the dev container",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runStart(cmd, opts)
		},
	}

	cmd.Flags().StringVarP(&opts.nameFlag, "name", "n", "", "Container name")
	cmd.Flags().StringArrayVarP(&opts.ports, "publish", "p", nil, "Publish a container port to the host (e.g. 3000:3000)")
	cmd.Flags().StringArrayVarP(&opts.volumes, "volume", "v", nil, "Mount an extra volume or bind mount")
	cmd.Flags().StringArrayVarP(&opts.envVars, "env", "e", nil, "Set environment variable (KEY=VAL)")
	cmd.Flags().BoolVar(&opts.verbose, "verbose", false, "Stream full Docker build output")
	return cmd
}

func runStart(cmd *cobra.Command, opts startOptions) error {
	nameFlag := opts.nameFlag
	ports := opts.ports
	volumes := opts.volumes
	envVars := opts.envVars
	rebuild := opts.rebuild
	verbose := opts.verbose

	ctx := cmd.Context()
	dcli, err := connectAndPing(ctx)
	if err != nil {
		return err
	}
	defer dcli.Close()

	reg, err := state.Load()
	if err != nil {
		return fmt.Errorf("load state registry: %w", err)
	}

	t, err := resolveOrInitStartTarget(ctx, dcli, reg, nameFlag)
	if err != nil {
		return err
	}
	if t.RootPath == "" {
		return fmt.Errorf("could not determine host root path for container %q", t.Name)
	}
	if err := reg.CheckNameUnique(t.Name, t.RootPath); err != nil {
		return err
	}

	out := cmd.OutOrStdout()
	now := time.Now().UTC()

	if !rebuild && t.Info != nil {
		if isRunning(t.Info) {
			if err := lockfile.Write(t.RootPath, t.Info.ID); err != nil {
				return fmt.Errorf("write %s: %w", lockfile.FileName, err)
			}
			syncEntryFromInspect(reg, t, state.StatusRunning, now)
			if err := reg.Save(); err != nil {
				return fmt.Errorf("save state registry: %w", err)
			}
			fmt.Fprintf(out, "Container %q (%s) is already running.\n", t.Name, shortID(t.Info.ID))
			return nil
		}
		if err := dcli.StartContainer(ctx, t.Info.ID); err != nil {
			return fmt.Errorf("start container %q: %w", t.Name, err)
		}
		if err := lockfile.Write(t.RootPath, t.Info.ID); err != nil {
			return fmt.Errorf("write %s: %w", lockfile.FileName, err)
		}
		syncEntryFromInspect(reg, t, state.StatusRunning, now)
		if err := reg.Save(); err != nil {
			return fmt.Errorf("save state registry: %w", err)
		}
		fmt.Fprintf(out, "Started container %q (%s) with %s mounted at %s\n", t.Name, shortID(t.Info.ID), t.RootPath, docker.WorkspaceDir)
		return nil
	}

	// Load and validate config, env, ports, volumes, and Dockerfile BEFORE
	// tearing down any existing container on --rebuild.
	cfg, err := config.LoadConfig(t.RootPath)
	if err != nil {
		return fmt.Errorf("load %s: %w", config.ConfigFileName, err)
	}
	dotEnv, err := config.LoadDotEnv(t.RootPath)
	if err != nil {
		return fmt.Errorf("load %s: %w", config.EnvFileName, err)
	}
	mergedEnv, err := config.MergeEnv(cfg.Env, dotEnv, envVars)
	if err != nil {
		return err
	}

	rawPorts := append(append([]string(nil), cfg.Ports...), ports...)
	portSpecs := make([]config.PortSpec, 0, len(rawPorts))
	portStrings := make([]string, 0, len(rawPorts))
	for _, p := range rawPorts {
		ps, err := config.ParsePortSpec(p)
		if err != nil {
			return fmt.Errorf("invalid port %q: %w", p, err)
		}
		portSpecs = append(portSpecs, ps)
		portStrings = append(portStrings, ps.String())
	}

	rawVolumes := append(append([]string(nil), cfg.Volumes...), volumes...)
	volumeSpecs := make([]config.VolumeSpec, 0, len(rawVolumes))
	for _, v := range rawVolumes {
		vs, err := config.ParseVolumeSpec(v)
		if err != nil {
			return fmt.Errorf("invalid volume %q: %w", v, err)
		}
		if vs.IsBind && strings.HasPrefix(vs.Source, ".") {
			absSrc, err := filepath.Abs(filepath.Join(t.RootPath, vs.Source))
			if err != nil {
				return fmt.Errorf("resolve bind mount path %q: %w", vs.Source, err)
			}
			vs.Source = absSrc
		}
		volumeSpecs = append(volumeSpecs, vs)
	}

	if _, err := dockerfile.Generate(cfg.Image, cfg.Packages); err != nil {
		return fmt.Errorf("validate Dockerfile: %w", err)
	}

	if rebuild && t.Info != nil {
		fmt.Fprintf(out, "Rebuilding container %q (removing existing resources)...\n", t.Name)
		if _, err := dcli.DeleteContainerAndResources(ctx, t.Info.ID, true); err != nil {
			return fmt.Errorf("remove existing container %q: %w", t.Name, err)
		}
		t.Info = nil
		t.ContainerID = ""
	}

	imageTag := docker.ImageTag(t.Name)
	fmt.Fprintf(out, "Building image %s (base: %s)...\n", imageTag, cfg.Image)
	if _, err := dcli.BuildImage(ctx, docker.BuildOptions{
		Name:      t.Name,
		BaseImage: cfg.Image,
		Packages:  cfg.Packages,
		Verbose:   verbose,
		Output:    out,
	}); err != nil {
		return fmt.Errorf("build image %s: %w", imageTag, err)
	}

	netName, err := dcli.EnsureNetwork(ctx, t.Name)
	if err != nil {
		return fmt.Errorf("ensure network: %w", err)
	}

	if err := dcli.EnsureManagedVolumes(ctx, t.Name, volumeSpecs); err != nil {
		return fmt.Errorf("ensure managed volumes: %w", err)
	}

	containerID, err := dcli.CreateAndStartContainer(ctx, docker.ContainerOptions{
		Name:    t.Name,
		RootDir: t.RootPath,
		Image:   imageTag,
		Network: netName,
		Env:     mergedEnv,
		Ports:   portSpecs,
		Volumes: volumeSpecs,
	})
	if err != nil {
		return fmt.Errorf("create and start container %q: %w", t.Name, err)
	}

	if err := lockfile.Write(t.RootPath, containerID); err != nil {
		return fmt.Errorf("write %s: %w", lockfile.FileName, err)
	}

	entry := state.Entry{
		Name:        t.Name,
		ContainerID: containerID,
		Path:        t.RootPath,
		Status:      state.StatusRunning,
		Image:       imageTag,
		Network:     netName,
		Ports:       portStrings,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if t.Entry != nil && !t.Entry.CreatedAt.IsZero() {
		entry.CreatedAt = t.Entry.CreatedAt
	}
	if err := reg.Upsert(entry); err != nil {
		return fmt.Errorf("update state registry: %w", err)
	}
	if err := reg.Save(); err != nil {
		return fmt.Errorf("save state registry: %w", err)
	}

	fmt.Fprintf(out, "Started container %q (%s)\n", t.Name, shortID(containerID))
	fmt.Fprintf(out, "  Image:     %s\n", imageTag)
	fmt.Fprintf(out, "  Network:   %s\n", netName)
	fmt.Fprintf(out, "  Workspace: %s -> %s\n", t.RootPath, docker.WorkspaceDir)
	return nil
}

func resolveOrInitStartTarget(ctx context.Context, dcli *docker.Client, reg *state.Registry, nameFlag string) (*target, error) {
	if nameFlag != "" {
		t, err := resolveTarget(ctx, dcli, reg, nameFlag)
		if err == nil {
			return t, nil
		}
		if !errors.Is(err, errTargetNotFound) {
			return nil, err
		}
		// Allow starting a brand-new named container from cwd when not yet registered.
		cwd, cwdErr := absWD()
		if cwdErr != nil {
			return nil, err
		}
		name := config.SanitizeName(nameFlag)
		if name == "" {
			return nil, fmt.Errorf("invalid container name %q", nameFlag)
		}
		return &target{
			Name:     name,
			RootPath: cwd,
		}, nil
	}

	t, err := resolveTarget(ctx, dcli, reg, "")
	if err == nil {
		return t, nil
	}
	if !errors.Is(err, errTargetNotFound) {
		return nil, err
	}

	cwd, cwdErr := absWD()
	if cwdErr != nil {
		return nil, cwdErr
	}
	name := config.DeriveName(cwd)
	if name == "" {
		return nil, fmt.Errorf("could not derive a valid container name from %q; pass --name <name>", cwd)
	}
	return &target{
		Name:     name,
		RootPath: cwd,
	}, nil
}

func syncEntryFromInspect(reg *state.Registry, t *target, status string, now time.Time) {
	entry := state.Entry{
		Name:        t.Name,
		ContainerID: t.Info.ID,
		Path:        t.RootPath,
		Status:      status,
		Image:       docker.ImageTag(t.Name),
		Network:     docker.NetworkName(t.Name),
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if t.Entry != nil {
		if t.Entry.Image != "" {
			entry.Image = t.Entry.Image
		}
		if t.Entry.Network != "" {
			entry.Network = t.Entry.Network
		}
		entry.Ports = t.Entry.Ports
		if !t.Entry.CreatedAt.IsZero() {
			entry.CreatedAt = t.Entry.CreatedAt
		}
	}
	_ = reg.Upsert(entry)
}
