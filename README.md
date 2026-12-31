# dotdev

A lightweight Go CLI for managing isolated **NVIDIA OpenShell** AI agent workspaces on macOS over a single Docker Desktop VM.

For architecture, wiring diagram, and specification, see [DESIGN.md](./DESIGN.md). For contributor and agent guidance, see [AGENTS.md](./AGENTS.md).

## Prerequisites

- macOS (Apple Silicon `arm64` or Intel `amd64`)
- [Docker Desktop for Mac](https://docs.docker.com/desktop/setup/install/mac-install/) running with **Settings → Resources → Network → Enable host networking**
- OpenShell gateway config in `/opt/homebrew/var/openshell/gateway.toml` (then `brew services restart openshell`):
  ```toml
  [openshell.drivers.docker]
  allow_driver_config = true
  ```
- Go `1.26+` and [`just`](https://github.com/casey/just) (only if building from source)

## Install

```bash
curl -fsSL https://raw.githubusercontent.com/tarek-hanna/rnd-dotdev/main/install.sh | sh
```

Installs to `~/.local/bin/dotdev` (override with `INSTALL_DIR` or pin with `DOTDEV_VERSION=<tag>`).

```bash
dotdev update --check   # check for a newer release
dotdev update           # download, verify SHA-256, and replace binary
dotdev doctor           # verify host prerequisites
```

## Quick Start

```bash
dotdev creds set OPENROUTER_API_KEY --allow-host openrouter.ai
dotdev creds set GH_TOKEN --allow-host api.github.com --allow-host github.com

mkdir my-workspace && cd my-workspace
dotdev init             # scaffolds .dotdev.yml, .dotdev.lock, .gitignore
dotdev start            # creates dotdev-my-workspace sandbox + persistent volumes
dotdev status           # inspect gateway, sandbox, volumes, and creds
```

Run agents and commands (pass `-n` / `--name <workspace>` to target from any directory):

```bash
dotdev agent opencode            # run OpenCode CLI
dotdev agent agy                 # run Antigravity CLI (agy)
dotdev agent copilot             # run GitHub Copilot CLI
dotdev agent --remote opencode   # OpenCode service + Tailscale HTTPS + pairing URL
dotdev remote stop opencode      # tear down Tailscale serve + port forward
dotdev editor vscode             # open /workspace/projects in VS Code over SSH
dotdev editor zed                # open /workspace/projects in Zed over SSH
dotdev exec ls -la               # run a command in /workspace
dotdev shell                     # open an interactive shell in /workspace
```

Lifecycle commands:

```bash
dotdev list                      # (alias: ls) show all tracked workspaces
dotdev stop                      # stop sandbox (preserves state & volumes)
dotdev restart                   # restart sandbox (does not reload .dotdev.yml)
dotdev rebuild                   # recreate sandbox from .dotdev.yml (volumes & creds preserved)
dotdev delete                    # remove sandbox (keeps volumes unless --volumes)
```

### Other Commands

| Command | Purpose |
|---|---|
| `dotdev creds set [--global \| --workspace <name>]` | Set a credential (global by default) |
| `dotdev creds list` | List tracked credentials |
| `dotdev creds remove [--workspace <name>] [--force]` | Remove a credential |
| `dotdev gh config show \| get \| set <username \| email>` | View or update global GitHub identity |
| `dotdev gh sign create \| import [--key <name>] [--username <name>] [--email <email>] [--global \| -n <ws>]` | Create or import an SSH commit signing key |
| `dotdev gh sign show \| remove [--global \| -n <ws>]` | Show or remove the configured SSH signing key |
| `dotdev config show \| get \| set` | View or update global OpenShell configuration |
| `dotdev config show --ssh [-n <ws>]` | Print the OpenShell SSH config block for a workspace |
| `dotdev editor vscode [-n <ws>] [--path <dir>]` | Connect VS Code Remote-SSH (defaults to `/workspace/projects`) |
| `dotdev editor zed [-n <ws>] [--path <dir>]` | Connect Zed Remote Development over SSH (defaults to `/workspace/projects`) |
| `dotdev doctor` | Verify host prerequisites |
| `dotdev version` | Print CLI version and commit |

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
| `just test [ARGS]` | Run Go unit tests (`go test [ARGS] ./...`) |
| `just build` | Compile `./dotdev` with version/commit `ldflags` |
| `just install` | Build and install to `~/.local/bin/dotdev` |
| `just openshell-build-image` | Build local `dotdev/openshell-agent:latest` base image |
| `just openshell-clean` | Remove OpenShell leftovers |
