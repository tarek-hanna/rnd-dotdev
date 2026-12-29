# dotdev

A lightweight Go CLI for reproducible, directory-scoped Ubuntu `26.04` dev containers on macOS — plus a shared **NVIDIA OpenShell** sandbox for running AI agent CLIs on the same Docker Desktop VM.

For architecture, wiring diagram, and full specification, see [DESIGN.md](./DESIGN.md). For contributor and agent guidance, see [AGENTS.md](./AGENTS.md).

## Prerequisites

- macOS (Apple Silicon `arm64` or Intel `amd64`)
- [Docker Desktop for Mac](https://docs.docker.com/desktop/setup/install/mac-install/) running
  - For OpenShell, enable **Settings → Resources → Network → Enable host networking**.
- Go `1.26+` and [`just`](https://github.com/casey/just) (only if building from source)

## Install

```bash
curl -fsSL https://raw.githubusercontent.com/tarek-hanna/rnd-dotdev/main/install.sh | sh
```

Installs to `~/.local/bin/dotdev` (override with `INSTALL_DIR` or pin with `DOTDEV_VERSION=<tag>`). Update later with:

```bash
dotdev update --check   # check for a newer release
dotdev update           # download, verify SHA-256, and replace binary
```

Optional Fish completions:

```fish
mkdir -p ~/.config/fish/completions
dotdev completion fish > ~/.config/fish/completions/dotdev.fish
```

## Quick Start

### Per-Directory Dev Containers

```bash
cd /path/to/project
dotdev init             # scaffolds .dotdev.lock, .dotdev.yml, .env, .gitignore
dotdev start            # builds ubuntu:26.04 image & mounts cwd -> /workspace
dotdev shell            # opens interactive shell in /workspace
```

Common commands (pass `-n` / `--name <name>` to target from any directory):

```bash
dotdev exec ls -la      # run a command in /workspace
dotdev stop             # stop container
dotdev restart          # restart container (does not reload .dotdev.yml)
dotdev rebuild          # reload .dotdev.yml/.env, rebuild & recreate
dotdev delete --force   # remove container & dotdev-managed resources
dotdev list             # (alias: ls) show all tracked containers
```

### OpenShell Agent Sandbox

Release builds pull the slim base image from GHCR automatically, mount persistent volumes at `/workspace/projects` and `/workspace/config`, and install `opencode` and `agy` after sandbox creation.

Prerequisite in `/opt/homebrew/var/openshell/gateway.toml` (then `brew services restart openshell`):

```toml
[openshell.drivers.docker]
allow_driver_config = true
```

```bash
dotdev openshell init
dotdev openshell status
dotdev openshell creds set OPENROUTER_API_KEY --allow-host openrouter.ai
dotdev openshell creds set GH_TOKEN --allow-host api.github.com --allow-host github.com

dotdev openshell agent opencode           # run OpenCode CLI
dotdev openshell agent --remote opencode  # OpenCode service + Tailscale HTTPS + pairing URL
dotdev openshell agent agy                # run Antigravity CLI (agy)
dotdev openshell remote stop opencode     # tear down Tailscale serve + port forward
dotdev openshell shell                    # shell into /workspace
```

Other commands: `creds list|remove`, `config show|get|set`, `agent [--remote] <opencode|agy|copilot> [-- args]`, `remote start|stop|status`, `stop`, `down [--volumes]`, `rebuild`.

## Fork & Develop Locally

```bash
git clone https://github.com/<you>/rnd-dotdev.git
cd rnd-dotdev
just setup                  # go mod download && go mod tidy
just fmt && just lint       # gofmt + go vet (+ golangci-lint if installed)
just test                   # run unit tests
just install                # build & install local binary to ~/.local/bin/dotdev
just openshell-build-image  # build local dotdev/openshell-agent:latest base image
```

| Recipe | Purpose |
|---|---|
| `just setup` | Download and tidy Go dependencies |
| `just fmt` | Format Go files (`gofmt -w .`) |
| `just lint` | Run `go vet ./...` (and `golangci-lint` if installed) |
| `just test` | Run Go unit tests (`go test ./...`) |
| `just build` | Compile `./dotdev` with version/commit `ldflags` |
| `just install` | Build and install to `~/.local/bin/dotdev` |
| `just openshell-build-image` | Build local `dotdev/openshell-agent:latest` base image |
| `just openshell-clean` | Remove OpenShell leftovers (leaves Phase 1 containers untouched) |
