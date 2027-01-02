# Configuration Reference

## Host File Paths

All host state files are stored with `0700` directories and `0600` atomic file writes.

| Path | Purpose |
|---|---|
| `~/.config/dotdev/state.json` | Tracked workspace registry |
| `~/.config/dotdev/openshell/config.json` | Global OpenShell defaults, `allow_hosts`, provider metadata, and active remotes |
| `~/.config/dotdev/openshell/gateway.toml` | `dotdev`'s generated copy of the OpenShell gateway config (`[openshell.drivers.docker]`) |
| `/opt/homebrew/var/openshell/gateway.toml` (macOS Apple Silicon) or `/usr/local/var/openshell/gateway.toml` (macOS Intel) | Homebrew's active gateway config read by `sh.brew.openshell` (must enable `allow_driver_config = true`) |
| `~/.config/openshell/gateway.toml` (Linux; also `$XDG_CONFIG_HOME/openshell/gateway.toml`, `/etc/openshell/gateway.toml`, or `gateway.d/*.toml` drop-ins) | Linux active gateway config read by the `openshell-gateway` `systemd` user service (must enable `allow_driver_config = true`) |
| `~/.config/dotdev/openshell/policy.yaml` | Global baseline OpenShell sandbox policy |
| `~/.config/dotdev/openshell/sessions.json` | Persistent Mission Control HMAC signing key and active paired device sessions |
| `~/.config/dotdev/openshell/agent-metrics.json` | Idempotent per-turn agent token, context, cost, tool, and diff metrics rollup (no prompts or secrets) |
| `~/.config/dotdev/openshell/ssh_config` | Managed per-workspace SSH config blocks (`Include`d from `~/.ssh/config`) |
| `~/.config/dotdev/openshell/gh/` | Global GitHub identity and SSH signing key |
| `~/.config/dotdev/openshell/workspaces/<name>/policy.yaml` | Effective policy for workspace `<name>` |
| `~/.config/dotdev/openshell/workspaces/<name>/creds.json` | Non-secret metadata for workspace-scoped credentials |
| `~/.config/dotdev/openshell/workspaces/<name>/agent-sessions.json` | Non-secret active and archived ACP agent session index for workspace `<name>` |
| `~/.config/dotdev/openshell/workspaces/<name>/agent-journals/` | Host-side `seq`-numbered ACP event journals (`<id>.jsonl`) for workspace `<name>` |
| `<workspace>/.dotdev.yml` | Tracked workspace configuration |
| `<workspace>/.dotdev.lock` | Gitignored local workspace lock file |

## `.dotdev.yml` Schema

Starter template:

```yaml
name: my-workspace
# base_image: ghcr.io/tarek-hanna/rnd-dotdev/openshell-agent:latest

packages: []
  # - build-essential
  # - libsqlite3-dev

network:
  allow_registries: false
  allow_hosts: []
    # - api.nuget.org
  binaries: []
    # - /home/agent/.local/share/fnm/node-versions/current/installation/bin/node
    # - /home/agent/.local/share/fnm/node-versions/current/installation/bin/npm
    # - /home/agent/.bun/bin/bun
    # - /home/agent/.local/bin/uv
    # - /home/agent/.local/go/bin/go
    # - /home/agent/.dotnet/dotnet
  ports: []
    # - "4200"
    # - "6060"

creds:
  global: []
    # - OPENROUTER_API_KEY
    # - GH_TOKEN
  workspace: []
    # - MY_WORKSPACE_TOKEN
```

| Field | Default | Notes |
|---|---|---|
| `name` | Directory name | Used for sandbox (`dotdev-<name>`) and volume names (`dotdev-<name>-projects`, `dotdev-<name>-config`) |
| `base_image` | Release GHCR tag or `dotdev/openshell-agent:latest` | Optional override for base container image |
| `packages` | `[]` | Installed via `apt-get` in an in-memory layered Dockerfile when non-empty |
| `network.allow_registries` | `false` | Adds standard package registry domains (`pypi.org`, `files.pythonhosted.org`, `proxy.golang.org`, `sum.golang.org`). `registry.npmjs.org` is always included in `defaultAllowHosts` because `opencode.ai/v2/install` fetches from it. |
| `network.allow_hosts` | `[]` | Additional HTTPS (443) hosts merged with global baseline |
| `network.binaries` | `[]` | Additional executables permitted to make outbound HTTPS calls |
| `network.ports` | `[]` | Loopback-only (`127.0.0.1`) port forwards (`<port>` — OpenShell currently requires matching host and sandbox ports). Started automatically on `dotdev start` / `dotdev rebuild` (fails if a port cannot be bound) and stopped on `stop` / `delete` |
| `creds.global` | `[]` | Global provider names to attach (empty attaches all registered global providers) |
| `creds.workspace` | `[]` | Workspace-scoped provider names to attach |

## Global `config.json` Keys (`dotdev config get|set`)

| Key | Default | Notes |
|---|---|---|
| `sandbox_name` | `dotdev-openshell` | Default sandbox name when no workspace is specified |
| `image` | Release GHCR tag or `dotdev/openshell-agent:latest` | Base image tag (run `dotdev rebuild` after changing) |
| `gateway_port` | `8080` | Legacy/unused in v2 (retained for backward compatibility with existing `config.json` files; v2 uses the local Homebrew or `systemd` mTLS gateway on port `17670`) |
| `workspace_volume` | `dotdev-openshell-workspace` | Legacy/unused in v2 (retained for backward compatibility with existing `config.json` files; v2 uses per-workspace `projects`/`config` volumes) |
| `allow_hosts` | Built-in baseline | Comma-separated list; `dotdev config set allow_hosts` replaces custom hosts, while `LoadConfigFrom` (`mergeDefaultAllowHosts`) automatically retains/merges built-in `defaultAllowHosts` on load so upgrades never break built-in agent CLIs (`opencode`, `agy`, `copilot`) or GitHub access |
| `allow_registries` | `false` | `true` or `false` |

## Default Sandbox Policy (`policy.yaml`)

- **Process:** `run_as_user: "1000"`, `run_as_group: "1000"` (`agent`)
- **Landlock `read_only`:** `/usr`, `/lib`, `/proc`, `/dev/urandom`, `/etc`, `/bin`, `/sbin`, `/var/log`
- **Landlock `read_write`:** `/workspace`, `/tmp`, `/dev/null`, `/dev/ptmx`, `/dev/pts`, `/home/agent`
- **Default egress `binaries`:** `/usr/bin/curl`, `/usr/bin/git`, `/usr/bin/gh`, `/home/agent/.opencode/bin/opencode`, `/home/agent/.local/bin/agy`, `/home/agent/.local/bin/copilot`
- **Default egress `allow_hosts`:**
  - GitHub & Copilot: `github.com`, `api.github.com`, `raw.githubusercontent.com`, `release-assets.githubusercontent.com`, `api.githubcopilot.com`, `copilot-proxy.githubusercontent.com`
  - OpenRouter & OpenCode: `openrouter.ai`, `opencode.ai`, `models.opencode.ai`, `registry.npmjs.org` (emitted with L4 pass-through `port: 443`, `tls: skip` without `protocol`/`enforcement`/`access` so OpenShell skips TLS termination and HTTP `%2f` path rejection for scoped npm packages while still enforcing host, port, and binary allowlists)
  - Antigravity / Google: `antigravity.google`, `antigravity-cli-auto-updater-974169037036.us-central1.run.app`, `storage.googleapis.com`, `generativelanguage.googleapis.com`, `oauth2.googleapis.com`, `play.googleapis.com`, `daily-cloudcode-pa.googleapis.com`, `cloudcode-pa.googleapis.com`, `www.googleapis.com`, `aicode.googleapis.com`

## Mission Control Web Dashboard (`dotdev web`)

`dotdev web` persists multi-device browser sessions in `~/.config/dotdev/openshell/sessions.json` (`0700` directory, `0600` atomic writes) while keeping single-use pairing credentials strictly in memory:

- The 32-byte HMAC-SHA256 signing key and active paired device sessions (ID, device label, local/remote origin, Tailscale user, timestamps) are persisted in `sessions.json`, so paired browsers survive `dotdev web` restarts until their 12-hour TTL expires or they are revoked.
- Single-use pairing tokens and short codes are held strictly in memory (5-minute TTL, consumed on first redemption).
- Signing out (`POST /api/auth/logout`) or revoking a single device (`DELETE /api/auth/sessions/{id}`) immediately invalidates that device's session server-side and cancels any active `/api/logs/stream` SSE stream for that device without disconnecting other devices.
- Revoking all sessions (`POST /api/auth/revoke-all`) rotates the 32-byte signing key, clears all tracked sessions and pending pairing codes, cancels all active SSE log streams, and atomically updates `sessions.json`.
- The HTTP listener binds strictly to `127.0.0.1:<port>`, while the dashboard origin is isolated on `http://localhost:<port>` (requests to `127.0.0.1` redirect `GET`/`HEAD` to `localhost` and reject API/mutating calls with `403` so `dotdev_session` is never shared with `127.0.0.1:<port>` sandbox forwards).
- Paired browsers receive an `HttpOnly; Secure; SameSite=Strict` `dotdev_session` cookie (12-hour TTL; modern browsers treat `http://localhost` as a Secure Context).
- Settings edits made through the dashboard update `~/.config/dotdev/openshell/config.json` and push updated `policy.yaml` live to running workspaces; Git identity updates write to `~/.config/dotdev/openshell/gh/`.
- ACP agent control plane state is persisted on the host (`0700` directories, `0600` atomic writes) so session history remains readable when workspaces are stopped and cannot be tampered with by sandboxed agents:
  - `~/.config/dotdev/openshell/workspaces/<name>/agent-sessions.json` stores non-secret active and archived session summaries tagged by agent (`opencode`, `agy`, `copilot`).
  - `~/.config/dotdev/openshell/workspaces/<name>/agent-journals/<id>.jsonl` stores monotonic `seq`-numbered normalized ACP event journals (deleted on session purge or workspace deletion).
  - `~/.config/dotdev/openshell/agent-metrics.json` stores an idempotent `<sessionId>:<turnId>` rollup of per-turn token, context window, reported USD cost, duration, tool, and Git diff metrics with zero prompts or secrets.
- Raw credential values and SSH private keys are never exposed over HTTP.

## Installer Environment Variables (`install.sh`)

| Variable | Default | Purpose |
|---|---|---|
| `INSTALL_DIR` | `~/.local/bin` | Target directory for the `dotdev` binary |
| `DOTDEV_VERSION` | Latest release | Pin a specific release tag |
