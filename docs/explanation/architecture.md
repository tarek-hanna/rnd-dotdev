# `dotdev` Architecture & Design

`dotdev` v2 consolidates everything into a **single unified CLI** for **macOS** and **Linux (Ubuntu/Debian)** built on **NVIDIA OpenShell**, **Docker** (Docker Desktop on macOS or Docker Engine on Linux), and **Tailscale** — one mental model, zero custom proxy/secrets daemons, and consistent sandbox isolation across both host platforms.

## Architecture & Wiring Diagram

```mermaid
flowchart TB
    User["macOS / Linux Host / User"] --> CLI["dotdev CLI (~/.local/bin/dotdev)"]
    CLI -->|"update [--check]"| Releases["GitHub Releases + checksums.txt"]
    CLI -->|"remote opencode"| TS["Tailscale serve (host-only HTTPS)"]

    subgraph HostConfig["Host State (~/.config/dotdev/)"]
        State["state.json (workspace registry)"]
        GlobalCfg["openshell/config.json (global defaults, allow_hosts, provider metadata)"]
        WSFiles["openshell/workspaces/&lt;name&gt;/policy.yaml"]
    end

    CLI --> State
    CLI --> GlobalCfg
    CLI --> WSFiles

    subgraph Gateway["OpenShell Control Plane (macOS Homebrew or Linux systemd)"]
        OSCLI["openshell CLI (0.1.13)"]
        GW["openshell-gateway (sh.brew.openshell or systemd user service, mTLS https://127.0.0.1:17670)"]
        Driver["openshell-driver-docker (v0.1.12, allow_driver_config = true)"]
        OSCLI -->|"mTLS"| GW
        GW -->|"Unix socket"| Driver
    end

    CLI --> OSCLI
    WSFiles -.->|"--policy"| OSCLI

    subgraph DockerRuntime["Docker Runtime (Docker Desktop Host Networking on macOS / Docker Engine on Linux)"]
        Driver --> SupA["openshell-supervisor (Workspace A)"]
        Driver --> SupB["openshell-supervisor (Workspace B)"]

        SupA --> SandboxA["dotdev-work-a (uid 1000, Landlock + seccomp)"]
        SupB --> SandboxB["dotdev-personal (uid 1000, Landlock + seccomp)"]

        VolProjA["dotdev-work-a-projects"] -.->|"/workspace/projects"| SandboxA
        VolCfgA["dotdev-work-a-config"] -.->|"/workspace/config"| SandboxA

        VolProjB["dotdev-personal-projects"] -.->|"/workspace/projects"| SandboxB
        VolCfgB["dotdev-personal-config"] -.->|"/workspace/config"| SandboxB
    end

    GHCR["GHCR Slim Base Image (linux/amd64, linux/arm64)"] -.->|"auto-pull"| SandboxA
    GHCR -.->|"auto-pull"| SandboxB
    SupA -->|"Allowed HTTPS (443) + provider swap"| ExternalA["GitHub, OpenRouter, Gemini, Installer Hosts"]
    SupB -->|"Allowed HTTPS (443) + provider swap"| ExternalB["GitHub, OpenRouter, Gemini, Installer Hosts"]
```

## Host Platform Support

- **macOS (Apple Silicon `arm64` & Intel `amd64`):** Docker Desktop with **Settings → Resources → Network → Enable host networking**, Homebrew `openshell` (`sh.brew.openshell` service), and gateway config at `/opt/homebrew/var/openshell/gateway.toml` (or `/usr/local/var/openshell/gateway.toml` on Intel), restarted via `brew services restart openshell`.
- **Linux (Ubuntu / Debian, `amd64` & `arm64`):** Docker Engine (`sudo systemctl enable --now docker` and `sudo usermod -aG docker "$USER"`), OpenShell gateway managed via the `systemd` user service (`systemctl --user enable --now openshell-gateway`), and gateway config at `~/.config/openshell/gateway.toml` (or `$XDG_CONFIG_HOME/openshell/gateway.toml`, `/etc/openshell/gateway.toml`, or `gateway.d/*.toml` drop-ins), restarted via `systemctl --user restart openshell-gateway`.

Both platforms require the following `gateway.toml` configuration (or equivalent `gateway.d/*.toml` drop-in on Linux):

```toml
[openshell]
version = 2

[openshell.gateway]
compute_driver = "docker"

[openshell.drivers.docker]
socket_path = "/var/run/docker.sock"
allow_driver_config = true
```

## Key Design Decisions

- **Single unified CLI:** v1 direct-Docker containers and the duplicate `dotdev openshell ...` prefix are removed. Top-level commands (`init`, `start`, `stop`, `restart`, `rebuild`, `status`, `list`, `delete`, `exec`, `shell`, `agent`, `remote`, `creds`, `config`, `doctor`, `update`, `version`) manage OpenShell workspaces directly.
- **Workspace / meta-repo model:** an umbrella repo holds `.dotdev.yml` and `Justfile` recipes to clone member repos side-by-side under `/workspace/projects/`, giving one agent concurrent multi-repo context while keeping unrelated work separated in its own workspace.
- **Per-workspace named Docker volumes (no shared binary volume):**
  - `dotdev-<name>-projects` → `/workspace/projects`
  - `dotdev-<name>-config` → `/workspace/config`
  - Mounted via `--driver-config-json` (`allow_driver_config = true` under `[openshell.drivers.docker]`; `enable_bind_mounts` stays `false`).
  - Labeled with `openshell.ai/sandbox-attachable=true`, `openshell.ai/sandbox-attachable-workspace=default`, `com.dotdev.managed=true`, and `com.dotdev.workspace=<name>`.
  - OpenShell's built-in `persist_workspace` is tied to the sandbox instance record and deleted on `sandbox delete`, so `dotdev` uses explicit named volumes instead.
  - CLI binaries (`opencode`, `agy`, `copilot`) are kept strictly per-sandbox (no shared writable binary volume) to avoid cross-workspace tampering or session leakage.
- **Immutable base image + built-in post-create provisioning:**
  - `docker/openshell-agent.Dockerfile` ships only baseline OSS tooling, unprivileged `agent` (`1000:1000`, no `sudo`), pre-created `/workspace/projects` and `/workspace/config` mountpoints, `/home/agent/.opencode/bin`, and read-only `/etc/dotdev/AGENT_CONTEXT.md`.
  - Release builds inject `ghcr.io/tarek-hanna/rnd-dotdev/openshell-agent:<version>` via `-ldflags`; local builds default to `dotdev/openshell-agent:latest`. Remote images auto-pull when missing locally.
  - When `.dotdev.yml` defines `packages:`, `dotdev` layers them in memory (`USER root` → `apt-get` → `USER agent`) via `docker build` (no Docker SDK dependency).
  - `ProvisionAgentCLIs` stays internal in Go code, links CLI session/config dirs into `/workspace/config` (erroring on non-empty target dirs instead of silently skipping), preserves user-customized `AGENTS.md` files, and installs `opencode` (rewriting `%2f` → `/` for OpenShell's L7 proxy), `agy`, and `copilot`.
- **Policy & credential layering:**
  - Global baseline (`~/.config/dotdev/openshell/config.json`) + additive per-workspace overlay (`.dotdev.yml`) → `~/.config/dotdev/openshell/workspaces/<name>/policy.yaml`.
  - Default `binaries` stay strict (`curl`, `git`, `gh`, `opencode`, `agy`, `copilot`); `.dotdev.yml` starter template lists commented examples for user-space toolchains (`node`, `npm`, `bun`, `uv`, `go`, `dotnet`).
  - `LoadConfigFrom` automatically merges missing `defaultAllowHosts` (for `github`, `opencode`, `agy`, and `copilot`) into existing `config.json` files while preserving custom hosts, so upgrades stay aligned with built-in base image tools.
  - `registry.npmjs.org` is included in the global baseline even when `allow_registries: false` because `opencode.ai/v2/install` fetches from it.
  - `creds set` defaults to `--global` (`github`, `openrouter`) and supports `--workspace <name>` (`dotdev-ws-<name>-<key>`). Raw secrets never touch disk or argv. Removing a global credential warns/blocks when workspaces are tracked unless `--force`.
  - `policy.yaml` changes push live via `openshell policy set` for the active cwd workspace; provider attachment changes require `dotdev rebuild`.
- **Host editor integration (`dotdev editor vscode|zed`):**
  - Uses OpenShell's `openshell sandbox ssh-config <sandbox>` (`openshell ssh-proxy`) with zero exposed ports and zero changes to default `allow_hosts` / `binaries`.
  - Managed workspace SSH blocks live in `~/.config/dotdev/openshell/ssh_config` (`0600`) and are loaded via a single prepended `Include` line in `~/.ssh/config`. Blocks are removed on `dotdev delete`.
  - Remote editor servers (`vscode-server`, `zed-remote-server`) are intentionally lazy/ephemeral (not symlinked into `/workspace/config`) and rely on host-side download/upload (`remote.SSH.localServerDownload: "always"` for VS Code; `upload_binary_over_ssh: true` for Zed).
  - `dotdev config show --ssh [-w <ws>]` prints the editor-agnostic SSH config entry without mutating `~/.ssh/config`.
- **Primary gateway mode:** local mTLS gateway (`https://127.0.0.1:17670`) managed via Homebrew `sh.brew.openshell` on macOS or the `openshell-gateway` `systemd` user service on Linux. Legacy plaintext `--disable-tls` and dead Compose fallbacks are removed. `dotdev doctor` runs OS-aware checks for Docker Desktop (macOS) or Docker Engine + socket permissions (Linux), `openshell`, `openshell-driver-docker`, mTLS gateway reachability (which fails if host networking is disabled on macOS), and `allow_driver_config = true` in platform `gateway.toml` / `gateway.d/*.toml`.
- **Networking & remote access:** outbound is HTTPS `443` (`protocol: rest`, `enforcement: enforce`) to allowlisted hosts from allowlisted `binaries`. Previews use loopback forwarding; `agent --remote opencode` uses host-only `tailscale serve`.
- **Commit signing (`dotdev gh`):** optional, global by default (`~/.config/dotdev/openshell/gh/`, `0700` dir, `0600` key), overridable per workspace (`-w <name>`). Supports generating a dedicated `ed25519` signing key or importing an existing key file (warns on default host auth keys). Syncs the key and `/workspace/config/gitconfig` (`gpg.format = ssh`, `commit.gpgsign = true`) into sandboxes over stdin (never argv or host `~/.ssh` bind mounts).
- **Zero Docker SDK dependency:** `go.mod` depends only on `cobra`, `golang.org/x/term`, and `yaml.v3`.
- **Static security scanning (`just security`):** `.github/workflows/security.yml` runs `just semgrep --error` (Semgrep SAST inside `semgrep/semgrep` with `--config auto`) and `just trivy --exit-code 1` (Trivy CLI pinned and SHA-256 verified, scanning `vuln,misconfig,secret` at `HIGH,CRITICAL`), uploading SARIF reports to GitHub **Security > Code scanning**. Enforced as blocking required checks (`Semgrep SAST`, `Trivy FS & Secret Scan`) in `.github/rulesets.json`.
