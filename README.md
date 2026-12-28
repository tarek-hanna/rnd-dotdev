# dotdev

A lightweight Go CLI for reproducible, directory-scoped Ubuntu `26.04` dev containers on macOS — plus a shared **NVIDIA OpenShell** sandbox for running AI agent CLIs on the same Docker Desktop VM.

For architecture, wiring diagram, and design decisions, see [DESIGN.md](./DESIGN.md). Specs live in [`specs/`](./specs/).

## Prerequisites

- macOS (Apple Silicon `arm64` or Intel `amd64`)
- [Docker Desktop for Mac](https://docs.docker.com/desktop/setup/install/mac-install/) running
  - For OpenShell, enable **Settings → Resources → Network → Enable host networking**.
- Go 1.26+ and [`just`](https://github.com/casey/just) (to build/install from source)

## Install

### Quick install (recommended)

```bash
curl -fsSL https://raw.githubusercontent.com/tarek-hanna/rnd-dotdev/main/install.sh | sh
```

Installs to `~/.local/bin/dotdev` (override with `INSTALL_DIR` or pin a release with `DOTDEV_VERSION=<tag>`).

### Build from source

```bash
just install
```

Installs `dotdev` to `~/.local/bin/dotdev` (override with `INSTALL_DIR`).

Optional Fish completions:

```fish
mkdir -p ~/.config/fish/completions
dotdev completion fish > ~/.config/fish/completions/dotdev.fish
```

## Quick Start

### Dev Workshops (Per Directory)

```bash
cd /path/to/project
dotdev init      # scaffolds .dotdev.lock, .dotdev.yml, .env, .gitignore
dotdev start     # builds ubuntu:26.04 image & mounts cwd -> /workspace
dotdev shell     # opens interactive shell in /workspace
```

Common commands:

```bash
dotdev exec ls -la           # run a command in /workspace
dotdev stop                  # stop container
dotdev restart               # restart container (does not reload .dotdev.yml)
dotdev rebuild               # reload .dotdev.yml/.env, rebuild & recreate
dotdev delete --force        # remove container & all dotdev-managed resources
dotdev list                  # (alias: ls) show all tracked containers
```

Pass `-n` / `--name <name>` on any container command to target a container from any directory.

### OpenShell Agent Sandbox

```bash
just openshell-build-image          # build dotdev/openshell-agent:latest locally
dotdev openshell init               # install CLI/driver if needed & create dotdev-openshell
dotdev openshell status             # check gateway, sandbox, image & cred names
dotdev openshell creds set OPENROUTER_API_KEY --allow-host openrouter.ai
dotdev openshell creds set GH_TOKEN --allow-host api.github.com --allow-host github.com
dotdev openshell agent --remote opencode  # start OpenCode background service + Tailscale HTTPS + pairing QR
dotdev openshell agent agy                # run interactive agy CLI inside the OpenShell sandbox
dotdev openshell remote stop opencode     # tear down Tailscale serve + forward when done
dotdev openshell shell                    # open an interactive shell in /workspace
```

Other OpenShell commands: `creds list|remove`, `config show|get|set`, `agent [--remote] <opencode|agy|copilot> [-- extra-args]`, `remote start|stop|status`, `stop`, `down [--volumes]`, `rebuild`.

## Development (`Justfile`)

| Recipe | Purpose |
|---|---|
| `just setup` | Download and tidy Go dependencies |
| `just fmt` | Format Go files (`gofmt -w .`) |
| `just lint` | Run `go vet ./...` (and `golangci-lint` if installed) |
| `just build` | Compile `./dotdev` |
| `just install` | Build and install to `~/.local/bin/dotdev` |
| `just openshell-build-image` | Build `dotdev/openshell-agent:latest` |
| `just openshell-clean` | Remove OpenShell leftovers (leaves Phase 1 containers untouched) |
