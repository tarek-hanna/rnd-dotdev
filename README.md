# dotdev

Run isolated NVIDIA OpenShell AI agent workspaces on macOS and Linux (Ubuntu/Debian) over Docker.

## Prerequisites

### macOS (Apple Silicon `arm64` & Intel `amd64`)

- [Docker Desktop for Mac](https://docs.docker.com/desktop/setup/install/mac-install/) with **Settings → Resources → Network → Enable host networking**
- Homebrew `openshell` (`sh.brew.openshell` service)
- Gateway config at `/opt/homebrew/var/openshell/gateway.toml` (or `/usr/local/var/openshell/gateway.toml` on Intel), then restart with `brew services restart openshell`

### Linux (Ubuntu / Debian, `amd64` & `arm64`)

- [Docker Engine](https://docs.docker.com/engine/install/) running and accessible to your user:

  ```bash
  sudo systemctl enable --now docker
  sudo usermod -aG docker "$USER"
  ```

- OpenShell gateway managed via the `systemd` user service:

  ```bash
  systemctl --user enable --now openshell-gateway
  ```

- Gateway config at `~/.config/openshell/gateway.toml` (or `$XDG_CONFIG_HOME/openshell/gateway.toml`, `/etc/openshell/gateway.toml`, or `gateway.d/*.toml` drop-ins), then restart with `systemctl --user restart openshell-gateway`

### Required OpenShell Gateway Config (macOS & Linux)

Ensure your platform `gateway.toml` (or a `gateway.d/*.toml` drop-in on Linux) enables the Docker compute driver and `allow_driver_config`:

```toml
[openshell]
version = 2

[openshell.gateway]
compute_driver = "docker"

[openshell.drivers.docker]
socket_path = "/var/run/docker.sock"
allow_driver_config = true
```

### Building from Source (Optional)

- Go `1.26+`, [Bun](https://bun.sh), and [`just`](https://github.com/casey/just)

## Install

```bash
curl -fsSL https://raw.githubusercontent.com/tarek-hanna/rnd-dotdev/main/install.sh | sh
```

Installs to `~/.local/bin/dotdev`. Override with `INSTALL_DIR` or pin a release with `DOTDEV_VERSION=<tag>`.

```bash
dotdev doctor           # verify host prerequisites
dotdev update --check   # check for a newer release
dotdev update           # download, verify SHA-256, and replace binary
```

## Quick Start

Register credentials globally, initialize a workspace, and launch an agent:

```bash
dotdev creds set OPENROUTER_API_KEY --allow-host openrouter.ai
dotdev creds set GH_TOKEN --allow-host api.github.com --allow-host github.com

mkdir my-workspace && cd my-workspace
dotdev init             # scaffold .dotdev.yml, .dotdev.lock, .gitignore
dotdev start            # create sandbox and persistent volumes
dotdev agent opencode   # or: agy, copilot
```

## Common Commands

Pass `-w` / `--workspace <workspace>` to target a workspace from any directory. See the full [CLI reference](./docs/reference/cli.md) for all flags.

| Command | Purpose |
|---|---|
| `dotdev list` (`ls`) | Show all tracked workspaces |
| `dotdev status` | Inspect gateway, sandbox, volumes, and creds |
| `dotdev stop` / `restart` | Stop or restart a sandbox (does not reload `.dotdev.yml`) |
| `dotdev rebuild` | Recreate sandbox from `.dotdev.yml` (volumes and creds preserved) |
| `dotdev delete` | Remove sandbox (keeps volumes unless `--volumes --force`) |
| `dotdev exec <cmd...>` / `shell` | Run a command or open a shell in `/workspace` |
| `dotdev agent opencode \| agy \| copilot` | Launch an agent CLI inside the sandbox |
| `dotdev agent --remote opencode` | Expose OpenCode via Tailscale HTTPS (`remote stop` tears it down) |
| `dotdev web [--remote] [--read-only]` | Launch the Mission Control web dashboard with QR pairing, live ACP agent sessions (`opencode`, `agy`, `copilot`), per-workspace history, and usage metrics |
| `dotdev expose <port...>` | Forward sandbox port(s) to `127.0.0.1` (`list`, `stop`) |
| `dotdev editor vscode \| zed` | Open `/workspace/projects` in a host editor over SSH |
| `dotdev creds set \| list \| remove` | Manage global or workspace credentials |
| `dotdev gh config \| sign` | Manage Git identity and SSH commit signing |
| `dotdev config show [--ssh] \| get \| set` | Inspect or update global OpenShell configuration |

## Documentation

Browse the full documentation under [docs/](./docs/README.md):

- Tutorial: [Create your first workspace](./docs/tutorials/first-workspace.md)
- How-to guides: [Connect editors](./docs/how-to/connect-editors.md), [Commit signing](./docs/how-to/commit-signing.md), [Remote OpenCode access](./docs/how-to/remote-access.md), [Customize a workspace](./docs/how-to/customize-workspace.md)
- Reference: [CLI](./docs/reference/cli.md), [Configuration](./docs/reference/configuration.md)
- Explanation: [Architecture & Design](./docs/explanation/architecture.md)

## Contributing & Security

- Development setup, checks, and PR workflow: [CONTRIBUTING.md](./CONTRIBUTING.md)
- Maintainer and agent guide: [AGENTS.md](./AGENTS.md)
- Report vulnerabilities privately: [SECURITY.md](./SECURITY.md)
- Release history: [CHANGELOG.md](./CHANGELOG.md)
- License: [MIT](./LICENSE)
