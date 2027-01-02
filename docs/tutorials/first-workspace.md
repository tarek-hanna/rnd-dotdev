# Create Your First Workspace

Create an isolated OpenShell workspace, run an AI agent inside it, and clean up safely.

## Prerequisites

### macOS (Apple Silicon `arm64` & Intel `amd64`)

- Docker Desktop running with **Settings → Resources → Network → Enable host networking**
- Homebrew `openshell` (`sh.brew.openshell` service) configured at `/opt/homebrew/var/openshell/gateway.toml` (or `/usr/local/var/openshell/gateway.toml` on Intel)
- After updating `gateway.toml`, restart with `brew services restart openshell`

### Linux (Ubuntu / Debian, `amd64` & `arm64`)

- Docker Engine enabled and accessible to your user:

  ```bash
  sudo systemctl enable --now docker
  sudo usermod -aG docker "$USER"
  ```

- OpenShell gateway enabled via the `systemd` user service:

  ```bash
  systemctl --user enable --now openshell-gateway
  ```

- Gateway configured at `~/.config/openshell/gateway.toml` (or `$XDG_CONFIG_HOME/openshell/gateway.toml`, `/etc/openshell/gateway.toml`, or `gateway.d/*.toml` drop-ins), then restart with `systemctl --user restart openshell-gateway`

### Required `gateway.toml` Snippet (macOS & Linux)

```toml
[openshell]
version = 2

[openshell.gateway]
compute_driver = "docker"

[openshell.drivers.docker]
socket_path = "/var/run/docker.sock"
allow_driver_config = true
```

## 1. Install `dotdev`

Run the installer script:

```bash
curl -fsSL https://raw.githubusercontent.com/tarek-hanna/rnd-dotdev/main/install.sh | sh
```

Verify your host environment:

```bash
dotdev doctor
```

Fix any reported issues before continuing.

## 2. Register Global Credentials

Add your provider keys globally so every workspace can attach them without storing raw tokens on disk:

```bash
dotdev creds set OPENROUTER_API_KEY --allow-host openrouter.ai
dotdev creds set GH_TOKEN --allow-host api.github.com --allow-host github.com
```

Each command prompts for the secret value securely without placing it in shell history or CLI arguments.

## 3. Initialize and Start a Workspace

Create a directory for your workspace repository and initialize it:

```bash
mkdir my-workspace && cd my-workspace
dotdev init
dotdev start
```

`dotdev init` writes `.dotdev.yml`, `.dotdev.lock`, and updates `.gitignore`. `dotdev start` creates the `dotdev-my-workspace` sandbox along with two persistent Docker volumes:

- `dotdev-my-workspace-projects` mounted at `/workspace/projects`
- `dotdev-my-workspace-config` mounted at `/workspace/config`

## 4. Inspect Status and Run an Agent

Check the gateway, sandbox, volumes, and attached credentials:

```bash
dotdev status
```

Launch an agent CLI inside the sandbox:

```bash
dotdev agent opencode
# or:
dotdev agent agy
dotdev agent copilot
```

Run a one-off command or open an interactive shell:

```bash
dotdev exec ls -la /workspace/projects
dotdev shell
```

## 5. Clean Up

Stop the sandbox while keeping state and volumes:

```bash
dotdev stop
```

Remove the sandbox while preserving persistent volumes:

```bash
dotdev delete
```

To delete persistent volumes as well, pass `--volumes --force`.

## Next Steps

- [Connect VS Code or Zed over SSH](../how-to/connect-editors.md)
- [Configure SSH commit signing](../how-to/commit-signing.md)
- [Customize `.dotdev.yml`](../how-to/customize-workspace.md)
