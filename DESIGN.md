# `dotdev` Architecture & Specification

`dotdev` is a macOS-focused Go CLI providing two complementary layers on top of a **single Docker Desktop VM**:

1. **Per-directory dev workshops** — reproducible `ubuntu:26.04` containers managed directly via the Docker Engine Go SDK.
2. **Shared OpenShell agent sandbox** — a single policy-locked `dotdev-openshell` sandbox managed via the `openshell` CLI for running AI agent CLIs (`opencode`, `agy`, `copilot`).

## Architecture & Wiring Diagram

```mermaid
flowchart TB
    User["macOS Terminal / User"] --> CLI["dotdev binary (~/.local/bin/dotdev)"]
    CLI -->|"update [--check]"| Releases["GitHub Releases + checksums.txt"]

    subgraph Phase1["Per-Directory Dev Workshops"]
        CLI -->|"Go Docker SDK"| DockerAPI["Docker Engine Socket"]
        CLI --> Lock[".dotdev.lock (plain container_id)"]
        CLI --> State["~/.config/dotdev/state.json (names, IDs, paths)"]
        ProjDir["Host Project Dir (.dotdev.yml, .env)"] -.->|"bind mount"| Workshop
    end

    subgraph OpenShellHost["OpenShell Control Plane (macOS Host)"]
        CLI -->|"dotdev openshell ..."| OSCLI["openshell CLI (Homebrew 0.1.13)"]
        OSCLI -->|"mTLS https://127.0.0.1:17670"| GW["openshell-gateway (launchd: sh.brew.openshell)"]
        GW -->|"Unix socket"| Driver["openshell-driver-docker (v0.1.12, ~/.local/libexec/openshell)"]
        OSCfg["~/.config/dotdev/openshell/ (config.json, policy.yaml, gateway.toml)"] -.-> CLI
        OSCfg -.->|"--policy"| OSCLI
        CLI -->|"remote opencode"| TS["Tailscale serve (HTTPS on host only)"]
    end

    subgraph DockerDesktop["Docker Desktop (Single Linux VM, Host Networking Enabled)"]
        DockerAPI --> Workshop["dotdev/&lt;name&gt;:latest Container (/workspace, dotdev-net-&lt;name&gt;)"]
        Driver -->|"Docker socket"| Sup["openshell-supervisor (network_mode=Host)"]
        Sup <-->|"gRPC callback https://127.0.0.1:17670"| GW
        Sup -->|"Landlock + seccomp + allowlist"| Sandbox["dotdev-openshell Sandbox (uid 1000, /workspace)"]
    end

    GHCR["GHCR Base Image (linux/amd64, linux/arm64)"] -.->|"auto-pull on release"| Sandbox
    CLI -.->|"post-create exec (opencode, agy)"| Sandbox
    Sup -->|"Allowed HTTPS (443) + provider swap"| External["External APIs (GitHub, OpenRouter, Gemini, npmjs, GCS)"]
```

> **macOS Docker Desktop requirement:** enable **Settings → Resources → Network → Enable host networking** so `openshell-supervisor` inside Docker Desktop's VM can reach `openshell-gateway` on `https://127.0.0.1:17670`.

---

## 1. Per-Directory Dev Workshops

### Commands

| Command | Behavior |
|---|---|
| `dotdev init` | Scaffolds `.dotdev.lock` (empty), `.dotdev.yml`, `.env`, and updates `.gitignore`. Fails if already initialized. |
| `dotdev start` | Reads `.dotdev.yml`/`.env`, builds in-memory `ubuntu:26.04` image (`dotdev/<name>:latest`), creates bridge network `dotdev-net-<name>`, starts container mounted at `/workspace`, writes container ID to `.dotdev.lock` and `state.json`. |
| `dotdev stop` | Stops the resolved container. |
| `dotdev restart` | Calls `ContainerRestart` only; does **not** reload `.dotdev.yml` or `.env`. |
| `dotdev rebuild` | Validates `.dotdev.yml`, `.env`, ports, volumes, and Dockerfile **before** deleting managed resources, then rebuilds and recreates the container. |
| `dotdev exec <cmd...>` | Executes a command inside `/workspace` (`SetInterspersed(false)` so flags like `ls -la` need no `--`). Propagates remote exit code. |
| `dotdev shell` | Opens an interactive shell inside `/workspace`. Propagates remote exit code. |
| `dotdev delete [--force]` | Removes only Docker resources labeled `com.dotdev.managed=true` and `com.dotdev.name=<name>` (plus anonymous volumes), removes `.dotdev.lock`, and updates `state.json`. Never touches host bind mounts or external named volumes. |
| `dotdev list` (alias: `ls`) | Lists all tracked containers from `state.json` with live Docker status. |

### State, Labels & Resolution

- **Project-local `.dotdev.lock`:** plain container ID only (gitignored).
- **Central `~/.config/dotdev/state.json`:** `0700` directory, `0600` atomic write. Enforces unique container names across root paths so `-n` / `--name <name>` works from any directory.
- **Labels:** `com.dotdev.managed=true`, `com.dotdev.name=<name>`, `com.dotdev.workdir=<root>`.
- **Network & ports:** dedicated bridge network `dotdev-net-<name>`. Port bindings default to `127.0.0.1` unless explicitly specified otherwise (e.g., `0.0.0.0:3000:3000`).
- **In-memory Dockerfile:** `ubuntu:26.04` base with `ca-certificates`, `curl`, and validated `.dotdev.yml` `packages:`.
- **Exit codes:** `0` success, `1` runtime error, `2` flag/usage error, or the remote command's exit code for `exec` / `shell`.

---

## 2. Shared OpenShell Agent Sandbox

### Image & Post-Create Provisioning

- **Immutable base image (`docker/openshell-agent.Dockerfile`):** ships only baseline OSS tooling (`bash`, `ca-certificates`, `curl`, `gh`, `git`, `jq`, `openssh-client`, `ripgrep`), unprivileged user `agent` (`1000:1000`, no `sudo`), `/home/agent/.opencode/bin`, pre-created volume mountpoints (`/workspace/projects`, `/workspace/config` owned by `agent:agent`), and read-only `/etc/dotdev/AGENT_CONTEXT.md` (`0755` dir, `0644` file) symlinked into both `/home/agent` and `/workspace` (`.config/opencode`, `.gemini`, `.copilot`).
- **Persistent named Docker volumes (`--driver-config-json`):** `dotdev` mounts two named Docker volumes inside `/workspace` rather than mounting `/workspace` itself (so image defaults and `AGENT_CONTEXT.md` symlinks are never shadowed, and data survives full `delete` + `create` rebuilds):
  - `dotdev-openshell-projects` → `/workspace/projects` (cloned repos and worktrees).
  - `dotdev-openshell-config` → `/workspace/config` (`opencode`, `opencode-data`, `gemini`, `copilot`, and `gh` config/session dirs; API tokens stay strictly in OpenShell providers).
  - Requires `allow_driver_config = true` under `[openshell.drivers.docker]` in the OpenShell gateway config (e.g. `/opt/homebrew/var/openshell/gateway.toml`); `enable_bind_mounts` remains `false` so host filesystem isolation is preserved.
  - Note: OpenShell's built-in `persist_workspace` is tied to the sandbox instance record and is destroyed on `sandbox delete`, which is why `dotdev` uses explicit named volumes instead.
- **Release vs local pairing (`DefaultImageTag`):**
  - Local builds (`just build` / `just install`) default to `dotdev/openshell-agent:latest` (built via `just openshell-build-image`).
  - Release builds inject `ghcr.io/tarek-hanna/rnd-dotdev/openshell-agent:<version>` via `-ldflags`.
  - On `init`/`rebuild`, if a configured image references a remote registry host (`IsRemoteImage`) and is missing locally, `dotdev` runs `docker pull` automatically.
- **Built-in post-create provisioning (`ProvisionAgentCLIs`):** kept strictly internal in `internal/openshell/client.go` (not user-editable). Runs automatically via `openshell sandbox exec` at the end of `CreateSandbox` (covering both `init` and `rebuild`), sets `HOME=/home/agent`, runs with no `sudo`, and idempotently installs:
  - `opencode` from `https://opencode.ai/v2/install` (rewriting `%2f` → `/` via `sed` because OpenShell's L7 REST proxy drops TLS connections with `%2f` in npmjs URL paths).
  - `agy` from `https://antigravity.google/cli/install.sh`.

### Runtime Policy & Network Allowlist

All state lives in `~/.config/dotdev/openshell/` (`0700` dir, `0600` atomic writes): `config.json`, `policy.yaml`, `gateway.toml`, and `docker-compose.yml`.

- **Filesystem (Landlock, `best_effort`):**
  - `read_only`: `/usr`, `/lib`, `/proc`, `/dev/urandom`, `/etc`, `/bin`, `/sbin`, `/var/log`.
  - `read_write`: `/workspace`, `/tmp`, `/dev/null`, `/home/agent`.
- **Process:** numeric `run_as_user: "1000"`, `run_as_group: "1000"`.
- **Default outbound allowlist (HTTPS 443, `protocol: rest`, `enforcement: enforce`):**
  - GitHub / Copilot: `github.com`, `api.github.com`, `api.githubcopilot.com`, `copilot-proxy.githubusercontent.com`
  - OpenRouter / OpenCode: `openrouter.ai`, `opencode.ai`, `models.opencode.ai`, `registry.npmjs.org`
  - Google / Antigravity: `antigravity.google`, `antigravity-cli-auto-updater-974169037036.us-central1.run.app`, `storage.googleapis.com`, `generativelanguage.googleapis.com`, `oauth2.googleapis.com`, `play.googleapis.com`, `daily-cloudcode-pa.googleapis.com`, `cloudcode-pa.googleapis.com`, `www.googleapis.com`, `aicode.googleapis.com`
- **Binaries allowed outbound:** `/usr/bin/curl`, `/usr/bin/git`, `/usr/bin/gh`, `/home/agent/.opencode/bin/opencode`, `/home/agent/.local/bin/agy`.
- **`allow_registries`:** when `true`, adds `registry.npmjs.org`, `pypi.org`, `files.pythonhosted.org`, `proxy.golang.org`, `sum.golang.org`.
- **Config updates:** `dotdev openshell config set <key> <value>` regenerates `policy.yaml` and pushes it live via `openshell policy set`. Note that `allow_hosts` is a literal comma-separated replacement list.

### Credentials

Raw secret values are **never** stored in `.env`, `.dotdev.yml`, `state.json`, `config.json`, `policy.yaml`, or CLI argv.

- `dotdev openshell creds set <KEY> --allow-host <host>` accepts hidden prompt, `--from-env`, or `--stdin` only.
- Auto-imports matching OpenShell provider profiles (`openrouter`, `github`) when missing, creates/updates the provider via env var, and attaches it exclusively to `dotdev-openshell`.
- `config.json` records metadata only (`name`, `allow_hosts`, `updated_at`).

### Commands & Remote Access

| Command | Behavior |
|---|---|
| `dotdev openshell init` | Ensures Docker Desktop is running, installs `openshell-driver-docker` (`v0.1.12`) and `openshell` CLI if missing, reuses or starts the gateway, writes bootstrap files, creates (or starts) `dotdev-openshell`, and runs post-create CLI provisioning. |
| `dotdev openshell status` | Reports gateway health, sandbox state, image, and registered credential names. |
| `dotdev openshell exec <cmd...>` | Executes a command inside `dotdev-openshell` (`SetInterspersed(false)`). |
| `dotdev openshell shell` | Connects interactively to `/workspace`. |
| `dotdev openshell agent [--remote] <opencode\|agy\|copilot> [-- args]` | Launches the CLI inside the sandbox. `--remote` is supported for **`opencode`** only. |
| `dotdev openshell remote start\|stop\|status [opencode]` | Host-only remote access for OpenCode: starts `opencode service` in the sandbox, forwards loopback port via `openshell forward`, exposes HTTPS on your tailnet via `tailscale serve`, and generates a native `opencode pair --url` link/QR. |
| `dotdev openshell creds set\|list\|remove` | Manages OpenShell provider credentials. |
| `dotdev openshell config show\|get\|set` | Reads/updates `~/.config/dotdev/openshell/config.json` and syncs `policy.yaml`. |
| `dotdev openshell stop` | Stops the sandbox. |
| `dotdev openshell down [--volumes]` | Stops/removes the sandbox (and removes the persistent `projects` and `config` Docker volumes when `--volumes` is passed). |
| `dotdev openshell rebuild` | Deletes and recreates the sandbox from the configured image (auto-pulling if remote), regenerates `policy.yaml`, re-runs post-create CLI provisioning (refreshing persistent dir links and `AGENTS.md` symlinks), and preserves the `projects`/`config` volumes and credentials. |

---

## 3. Updates, Releases & CI

- **`dotdev update [--check]`** (`internal/cli/update.go`): queries `https://api.github.com/repos/tarek-hanna/rnd-dotdev/releases/latest`, compares semver, detects Apple Silicon even under Rosetta 2 (`sysctl -n hw.optional.arm64`), verifies SHA-256 against `checksums.txt`, and atomically replaces the running executable.
- **Release workflow (`.github/workflows/release.yml`):** manual `workflow_dispatch` with optional `X.Y.Z` input (auto-increments patch from latest semver tag when empty, starting at `0.1.0`).
  1. Runs `.github/workflows/check.yml` (`go vet`, tests, build).
  2. Builds and pushes multi-arch (`linux/amd64`, `linux/arm64`) base image to `ghcr.io/tarek-hanna/rnd-dotdev/openshell-agent:{<version>,latest}`.
  3. Cross-compiles `darwin/arm64`, `darwin/amd64`, and `linux/amd64` binaries with `Version`, `Commit`, `BuildDate`, and `DefaultImageTag` injected via `-ldflags`, generates `checksums.txt`, and creates the GitHub Release + tag.
- **Repository rules (`.github/rulesets.json`):** `main` requires PRs, 1 approving review, code owner review, and status checks `"ci / Lint, test, and build"` + `"Verify commit signatures"`. `.github/workflows/sign.yml` runs on `pull_request` (and `workflow_dispatch`), not `push` to `main`, because GitHub's **Rebase and merge** strips local SSH signatures.
