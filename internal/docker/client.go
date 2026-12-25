package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"dotdev/internal/config"
	"dotdev/internal/dockerfile"

	"github.com/docker/docker/api/types/build"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/image"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/api/types/volume"
	"github.com/docker/docker/client"
	"github.com/docker/docker/pkg/stdcopy"
	"github.com/docker/go-connections/nat"
	"golang.org/x/term"
)

const (
	dockerMacInstallURL    = "https://docs.docker.com/desktop/setup/install/mac-install/"
	dockerEngineInstallURL = "https://docs.docker.com/engine/install/"
)

// Client wraps the official Docker Engine API client for dotdev operations.
type Client struct {
	api *client.Client
}

// NewClient initializes a Docker SDK client from environment variables with API version negotiation.
func NewClient() (*Client, error) {
	api, err := client.NewClientWithOpts(client.FromEnv, client.WithAPIVersionNegotiation())
	if err != nil {
		return nil, fmt.Errorf("create docker client: %w", err)
	}
	return &Client{api: api}, nil
}

// Close releases resources held by the underlying Docker SDK client.
func (c *Client) Close() error {
	if c.api == nil {
		return nil
	}
	return c.api.Close()
}

// Ping verifies that the Docker daemon is reachable.
func (c *Client) Ping(ctx context.Context) error {
	if _, err := c.api.Ping(ctx); err != nil {
		return fmt.Errorf(
			"docker daemon is not reachable: %w\n\nInstall or start Docker and try again:\n  - macOS: %s\n  - Linux/Engine: %s",
			err,
			dockerMacInstallURL,
			dockerEngineInstallURL,
		)
	}
	return nil
}

// BuildOptions configures an in-memory Docker image build.
type BuildOptions struct {
	Name      string
	BaseImage string
	Packages  []string
	Verbose   bool
	Output    io.Writer
}

type buildStreamMessage struct {
	Stream      string `json:"stream"`
	Status      string `json:"status"`
	Progress    string `json:"progress"`
	Error       string `json:"error"`
	ErrorDetail struct {
		Message string `json:"message"`
	} `json:"errorDetail"`
}

// BuildImage generates a Dockerfile in memory, builds it, and tags it deterministically for opts.Name.
func (c *Client) BuildImage(ctx context.Context, opts BuildOptions) (string, error) {
	df, err := dockerfile.Generate(opts.BaseImage, opts.Packages)
	if err != nil {
		return "", err
	}

	buildCtx, err := dockerfile.BuildContextTar(df)
	if err != nil {
		return "", err
	}

	tag := ImageTag(opts.Name)
	resp, err := c.api.ImageBuild(ctx, buildCtx, build.ImageBuildOptions{
		Dockerfile:  "Dockerfile",
		Tags:        []string{tag},
		Labels:      ManagedLabels(opts.Name),
		Remove:      true,
		ForceRemove: true,
	})
	if err != nil {
		return "", fmt.Errorf("build image %s: %w", tag, err)
	}
	defer resp.Body.Close()

	out := opts.Output
	if out == nil {
		out = io.Discard
	}

	dec := json.NewDecoder(resp.Body)
	for {
		var msg buildStreamMessage
		if err := dec.Decode(&msg); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return "", fmt.Errorf("read build output for %s: %w", tag, err)
		}

		errMsg := strings.TrimSpace(msg.ErrorDetail.Message)
		if errMsg == "" {
			errMsg = strings.TrimSpace(msg.Error)
		}
		if errMsg != "" {
			return "", fmt.Errorf("build image %s failed: %s", tag, errMsg)
		}

		if opts.Verbose {
			switch {
			case msg.Stream != "":
				fmt.Fprint(out, msg.Stream)
			case msg.Status != "" && msg.Progress != "":
				fmt.Fprintf(out, "%s %s\n", msg.Status, msg.Progress)
			case msg.Status != "":
				fmt.Fprintf(out, "%s\n", msg.Status)
			}
		}
	}

	return tag, nil
}

// EnsureNetwork ensures a dedicated bridge network exists for name and returns its network name.
func (c *Client) EnsureNetwork(ctx context.Context, name string) (string, error) {
	netName := NetworkName(name)
	_, err := c.api.NetworkInspect(ctx, netName, network.InspectOptions{})
	if err == nil {
		return netName, nil
	}
	if !IsNotFound(err) {
		return "", fmt.Errorf("inspect network %s: %w", netName, err)
	}

	_, err = c.api.NetworkCreate(ctx, netName, network.CreateOptions{
		Driver: "bridge",
		Labels: ManagedLabels(name),
	})
	if err != nil {
		return "", fmt.Errorf("create network %s: %w", netName, err)
	}
	return netName, nil
}

// EnsureManagedVolumes creates any missing non-bind named volumes with dotdev ownership labels.
// Pre-existing external volumes are left untouched.
func (c *Client) EnsureManagedVolumes(ctx context.Context, name string, volumes []config.VolumeSpec) error {
	for _, v := range volumes {
		if v.IsBind {
			continue
		}
		src := strings.TrimSpace(v.Source)
		if src == "" {
			continue
		}

		_, err := c.api.VolumeInspect(ctx, src)
		if err == nil {
			continue
		}
		if !IsNotFound(err) {
			return fmt.Errorf("inspect volume %s: %w", src, err)
		}

		_, err = c.api.VolumeCreate(ctx, volume.CreateOptions{
			Name:   src,
			Labels: ManagedLabels(name),
		})
		if err != nil {
			return fmt.Errorf("create volume %s: %w", src, err)
		}
	}
	return nil
}

// ContainerOptions configures container creation and startup.
type ContainerOptions struct {
	Name    string
	RootDir string
	Image   string
	Network string
	Env     []string
	Ports   []config.PortSpec
	Volumes []config.VolumeSpec
}

// CreateAndStartContainer creates a container bound to opts.RootDir:/workspace, starts it, and returns its ID.
func (c *Client) CreateAndStartContainer(ctx context.Context, opts ContainerOptions) (string, error) {
	mounts := make([]mount.Mount, 0, len(opts.Volumes)+1)
	mounts = append(mounts, mount.Mount{
		Type:   mount.TypeBind,
		Source: opts.RootDir,
		Target: WorkspaceDir,
	})

	for _, v := range opts.Volumes {
		mType := mount.TypeVolume
		if v.IsBind {
			mType = mount.TypeBind
		}
		mounts = append(mounts, mount.Mount{
			Type:     mType,
			Source:   v.Source,
			Target:   v.Target,
			ReadOnly: isReadOnlyMode(v.Mode),
		})
	}

	exposedPorts := nat.PortSet{}
	portBindings := nat.PortMap{}
	for _, p := range opts.Ports {
		proto := strings.TrimSpace(p.Protocol)
		if proto == "" {
			proto = "tcp"
		}
		natPort, err := nat.NewPort(proto, p.ContainerPort)
		if err != nil {
			return "", fmt.Errorf("invalid port %s/%s: %w", p.ContainerPort, proto, err)
		}
		hostIP := strings.TrimSpace(p.HostIP)
		if hostIP == "" {
			hostIP = "127.0.0.1"
		}
		exposedPorts[natPort] = struct{}{}
		portBindings[natPort] = append(portBindings[natPort], nat.PortBinding{
			HostIP:   hostIP,
			HostPort: p.HostPort,
		})
	}

	var netConfig *network.NetworkingConfig
	if opts.Network != "" {
		netConfig = &network.NetworkingConfig{
			EndpointsConfig: map[string]*network.EndpointSettings{
				opts.Network: {},
			},
		}
	}

	cfg := &container.Config{
		Image:        opts.Image,
		WorkingDir:   WorkspaceDir,
		Env:          opts.Env,
		Labels:       ContainerLabels(opts.Name, opts.RootDir),
		ExposedPorts: exposedPorts,
	}
	hostCfg := &container.HostConfig{
		Mounts:       mounts,
		PortBindings: portBindings,
	}

	resp, err := c.api.ContainerCreate(ctx, cfg, hostCfg, netConfig, nil, opts.Name)
	if err != nil {
		return "", fmt.Errorf("create container %s: %w", opts.Name, err)
	}

	if err := c.api.ContainerStart(ctx, resp.ID, container.StartOptions{}); err != nil {
		_ = c.api.ContainerRemove(ctx, resp.ID, container.RemoveOptions{
			Force:         true,
			RemoveVolumes: true,
		})
		return "", fmt.Errorf("start container %s (%s): %w", opts.Name, resp.ID, err)
	}

	return resp.ID, nil
}

// StartContainer starts an existing stopped container.
func (c *Client) StartContainer(ctx context.Context, id string) error {
	if err := c.api.ContainerStart(ctx, id, container.StartOptions{}); err != nil {
		return fmt.Errorf("start container %s: %w", id, err)
	}
	return nil
}

// StopContainer stops a running container with the given timeout in seconds.
func (c *Client) StopContainer(ctx context.Context, id string, timeoutSeconds int) error {
	timeout := timeoutSeconds
	if err := c.api.ContainerStop(ctx, id, container.StopOptions{Timeout: &timeout}); err != nil {
		return fmt.Errorf("stop container %s: %w", id, err)
	}
	return nil
}

// RestartContainer restarts a container with the given timeout in seconds.
func (c *Client) RestartContainer(ctx context.Context, id string, timeoutSeconds int) error {
	timeout := timeoutSeconds
	if err := c.api.ContainerRestart(ctx, id, container.StopOptions{Timeout: &timeout}); err != nil {
		return fmt.Errorf("restart container %s: %w", id, err)
	}
	return nil
}

// InspectContainer returns detailed inspection metadata for a container by ID or name.
func (c *Client) InspectContainer(ctx context.Context, idOrName string) (container.InspectResponse, error) {
	return c.api.ContainerInspect(ctx, idOrName)
}

// IsNotFound reports whether err represents a missing Docker resource.
func IsNotFound(err error) bool {
	return client.IsErrNotFound(err)
}

// FindContainerByName locates a container by name via Docker inspection.
func (c *Client) FindContainerByName(ctx context.Context, name string) (container.InspectResponse, error) {
	return c.InspectContainer(ctx, name)
}

// ExecOptions configures a command execution inside a running container.
type ExecOptions struct {
	ContainerID string
	Cmd         []string
	Workdir     string
	Env         []string
	Stdin       bool
	TTY         bool
	In          io.Reader
	Out         io.Writer
	Err         io.Writer
}

// Exec runs a command inside a running container and returns its exit code.
func (c *Client) Exec(ctx context.Context, opts ExecOptions) (int, error) {
	workdir := opts.Workdir
	if workdir == "" {
		workdir = WorkspaceDir
	}

	out := opts.Out
	if out == nil {
		out = io.Discard
	}
	errOut := opts.Err
	if errOut == nil {
		errOut = io.Discard
	}

	execResp, err := c.api.ContainerExecCreate(ctx, opts.ContainerID, container.ExecOptions{
		Cmd:          opts.Cmd,
		WorkingDir:   workdir,
		Env:          opts.Env,
		AttachStdin:  opts.Stdin,
		AttachStdout: true,
		AttachStderr: true,
		Tty:          opts.TTY,
	})
	if err != nil {
		return -1, fmt.Errorf("create exec: %w", err)
	}

	attachResp, err := c.api.ContainerExecAttach(ctx, execResp.ID, container.ExecAttachOptions{
		Tty: opts.TTY,
	})
	if err != nil {
		return -1, fmt.Errorf("attach exec: %w", err)
	}
	defer attachResp.Close()

	if opts.Stdin && opts.In != nil {
		go func() {
			_, _ = io.Copy(attachResp.Conn, opts.In)
			_ = attachResp.CloseWrite()
		}()
	}

	if opts.TTY {
		_, err = io.Copy(out, attachResp.Reader)
	} else {
		_, err = stdcopy.StdCopy(out, errOut, attachResp.Reader)
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return -1, fmt.Errorf("stream exec output: %w", err)
	}

	inspectResp, err := c.api.ContainerExecInspect(ctx, execResp.ID)
	if err != nil {
		return -1, fmt.Errorf("inspect exec: %w", err)
	}
	return inspectResp.ExitCode, nil
}

// ShellOptions configures an interactive shell session inside a running container.
type ShellOptions struct {
	ContainerID string
	Shell       string
	Workdir     string
}

// Shell attaches an interactive raw TTY shell inside a running container and returns its exit code.
func (c *Client) Shell(ctx context.Context, opts ShellOptions) (int, error) {
	inFd := int(os.Stdin.Fd())
	if !term.IsTerminal(inFd) {
		return -1, fmt.Errorf("stdin is not a terminal; interactive shell requires a TTY")
	}

	workdir := opts.Workdir
	if workdir == "" {
		workdir = WorkspaceDir
	}

	shellPath := strings.TrimSpace(opts.Shell)
	if shellPath == "" {
		shellPath = "/bin/bash"
	}
	if shellPath == "/bin/bash" {
		code, err := c.Exec(ctx, ExecOptions{
			ContainerID: opts.ContainerID,
			Cmd:         []string{"test", "-x", "/bin/bash"},
			Workdir:     workdir,
		})
		if err != nil || code != 0 {
			shellPath = "/bin/sh"
		}
	}

	var env []string
	if termEnv := os.Getenv("TERM"); termEnv != "" {
		env = append(env, "TERM="+termEnv)
	}

	execResp, err := c.api.ContainerExecCreate(ctx, opts.ContainerID, container.ExecOptions{
		Cmd:          []string{shellPath},
		WorkingDir:   workdir,
		Env:          env,
		AttachStdin:  true,
		AttachStdout: true,
		AttachStderr: true,
		Tty:          true,
	})
	if err != nil {
		return -1, fmt.Errorf("create shell exec: %w", err)
	}

	attachResp, err := c.api.ContainerExecAttach(ctx, execResp.ID, container.ExecAttachOptions{
		Tty: true,
	})
	if err != nil {
		return -1, fmt.Errorf("attach shell exec: %w", err)
	}
	defer attachResp.Close()

	oldState, err := term.MakeRaw(inFd)
	if err != nil {
		return -1, fmt.Errorf("enable raw terminal mode: %w", err)
	}
	defer func() {
		_ = term.Restore(inFd, oldState)
	}()

	resize := func() {
		w, h, err := term.GetSize(inFd)
		if err != nil || w <= 0 || h <= 0 {
			return
		}
		_ = c.api.ContainerExecResize(ctx, execResp.ID, container.ResizeOptions{
			Height: uint(h),
			Width:  uint(w),
		})
	}
	resize()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGWINCH)
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-sigCh:
				resize()
			case <-done:
				return
			}
		}
	}()
	defer func() {
		signal.Stop(sigCh)
		close(done)
	}()

	go func() {
		_, _ = io.Copy(attachResp.Conn, os.Stdin)
	}()

	if _, err := io.Copy(os.Stdout, attachResp.Reader); err != nil && !errors.Is(err, io.EOF) {
		return -1, fmt.Errorf("stream shell output: %w", err)
	}

	inspectResp, err := c.api.ContainerExecInspect(ctx, execResp.ID)
	if err != nil {
		return -1, fmt.Errorf("inspect shell exec: %w", err)
	}
	return inspectResp.ExitCode, nil
}

// DeleteResult summarizes every Docker resource removed by DeleteContainerAndResources.
type DeleteResult struct {
	ContainerID string
	Name        string
	Volumes     []string
	Network     string
	Image       string
}

// DeleteContainerAndResources removes a container and all linked dotdev-managed Docker artifacts.
// Host bind mounts and externally created volumes are never removed.
func (c *Client) DeleteContainerAndResources(ctx context.Context, idOrName string, force bool) (DeleteResult, error) {
	info, err := c.InspectContainer(ctx, idOrName)
	if err != nil {
		return DeleteResult{}, fmt.Errorf("inspect container %s: %w", idOrName, err)
	}

	if info.State != nil && info.State.Running && !force {
		return DeleteResult{}, fmt.Errorf("container %s is currently running; run `dotdev stop` first or pass --force", strings.TrimPrefix(info.Name, "/"))
	}

	name := ""
	if info.Config != nil && info.Config.Labels != nil {
		name = info.Config.Labels[LabelName]
	}
	if name == "" {
		name = strings.TrimPrefix(info.Name, "/")
	}

	res := DeleteResult{
		ContainerID: info.ID,
		Name:        name,
	}

	// Capture managed named volumes before deleting the container.
	var managedVolumes []string
	for _, m := range info.Mounts {
		if m.Type != mount.TypeVolume || m.Name == "" {
			continue
		}
		vol, err := c.api.VolumeInspect(ctx, m.Name)
		if err != nil {
			continue
		}
		if hasManagedLabels(vol.Labels, name) {
			managedVolumes = append(managedVolumes, m.Name)
		}
	}

	// Capture managed network before deleting the container.
	managedNetName := NetworkName(name)
	var candidateNetwork string
	if info.NetworkSettings != nil {
		if _, ok := info.NetworkSettings.Networks[managedNetName]; ok {
			candidateNetwork = managedNetName
		}
	}
	if candidateNetwork == "" {
		if _, err := c.api.NetworkInspect(ctx, managedNetName, network.InspectOptions{}); err == nil {
			candidateNetwork = managedNetName
		}
	}

	// Capture managed image before deleting the container.
	var candidateImageID string
	var candidateImageLabel string
	if info.Image != "" {
		imgInfo, _, err := c.api.ImageInspectWithRaw(ctx, info.Image)
		if err == nil && imgInfo.Config != nil && hasManagedLabels(imgInfo.Config.Labels, name) {
			candidateImageID = info.Image
			if info.Config != nil && info.Config.Image != "" {
				candidateImageLabel = info.Config.Image
			} else {
				candidateImageLabel = ImageTag(name)
			}
		}
	}

	// Remove the container (and any anonymous volumes).
	if err := c.api.ContainerRemove(ctx, info.ID, container.RemoveOptions{
		RemoveVolumes: true,
		Force:         force,
	}); err != nil {
		return res, fmt.Errorf("remove container %s: %w", info.ID, err)
	}

	// Remove managed named volumes matching this container name.
	for _, volName := range managedVolumes {
		if err := c.api.VolumeRemove(ctx, volName, force); err == nil {
			res.Volumes = append(res.Volumes, volName)
		}
	}

	// Remove managed network if no other containers remain attached.
	if candidateNetwork != "" {
		netInfo, err := c.api.NetworkInspect(ctx, candidateNetwork, network.InspectOptions{})
		if err == nil && hasManagedLabels(netInfo.Labels, name) && len(netInfo.Containers) == 0 {
			if err := c.api.NetworkRemove(ctx, netInfo.ID); err == nil {
				res.Network = candidateNetwork
			}
		}
	}

	// Remove managed image if no other container references it.
	if candidateImageID != "" {
		if _, err := c.api.ImageRemove(ctx, candidateImageID, image.RemoveOptions{
			Force:         false,
			PruneChildren: true,
		}); err == nil {
			res.Image = candidateImageLabel
		}
	}

	return res, nil
}

// CleanupManagedResources removes orphaned dotdev-managed volumes, network, and image
// matching the given container name when the container itself is already missing.
func (c *Client) CleanupManagedResources(ctx context.Context, name string, force bool) DeleteResult {
	res := DeleteResult{Name: name}

	if volList, err := c.api.VolumeList(ctx, volume.ListOptions{}); err == nil {
		for _, v := range volList.Volumes {
			if v != nil && hasManagedLabels(v.Labels, name) {
				if err := c.api.VolumeRemove(ctx, v.Name, force); err == nil {
					res.Volumes = append(res.Volumes, v.Name)
				}
			}
		}
	}

	managedNetName := NetworkName(name)
	if netInfo, err := c.api.NetworkInspect(ctx, managedNetName, network.InspectOptions{}); err == nil {
		if hasManagedLabels(netInfo.Labels, name) && len(netInfo.Containers) == 0 {
			if err := c.api.NetworkRemove(ctx, netInfo.ID); err == nil {
				res.Network = managedNetName
			}
		}
	}

	imageTag := ImageTag(name)
	if imgInfo, _, err := c.api.ImageInspectWithRaw(ctx, imageTag); err == nil {
		if imgInfo.Config != nil && hasManagedLabels(imgInfo.Config.Labels, name) {
			if _, err := c.api.ImageRemove(ctx, imageTag, image.RemoveOptions{
				Force:         false,
				PruneChildren: true,
			}); err == nil {
				res.Image = imageTag
			}
		}
	}

	return res
}

func hasManagedLabels(labels map[string]string, name string) bool {
	if labels == nil {
		return false
	}
	return labels[LabelManaged] == "true" && labels[LabelName] == name
}

func isReadOnlyMode(mode string) bool {
	for _, part := range strings.Split(mode, ",") {
		if strings.TrimSpace(part) == "ro" {
			return true
		}
	}
	return false
}
