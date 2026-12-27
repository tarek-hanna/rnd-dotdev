# dotdev

A lightweight Go CLI for spinning up reproducible, directory-scoped Ubuntu `26.04` development workshops on macOS — plus a singleton, policy-locked **NVIDIA OpenShell** sandbox for running autonomous AI agent CLIs on the same Docker Desktop VM.

> **Status:** Implemented and working on macOS (Apple Silicon `arm64`).
> Specs: [SPEC.md](./specs/SPEC.md) (Phase 1 dev workshops) · [SPEC-V2.md](./specs/SPEC-V2.md) (isolation alternatives) · [SPEC-OPENSHELL.md](./specs/SPEC-OPENSHELL.md) (singleton OpenShell agent sandbox).

## Architecture & Wiring Diagram

```mermaid
flowchart TB
    User["macOS Terminal / User"] --> CLI["dotdev binary (~/.local/bin/dotdev)"]

    subgraph Phase1["Phase 1: Per-Directory Dev Workshops"]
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
    end

    subgraph DockerDesktop["Docker Desktop (Single Linux VM, Host Networking Enabled)"]
        DockerAPI --> Workshop["dotdev/&lt;name&gt;:latest Container (root, /workspace, dedicated bridge net)"]
        Driver -->|"Docker socket"| Sup["openshell-supervisor (network_mode=Host)"]
        Sup <-->|"gRPC callback https://127.0.0.1:17670"| GW
        Sup -->|"Landlock + seccomp + allowlist"| Sandbox["dotdev-openshell Singleton (dotdev/openshell-agent:latest, uid 1000, /workspace)"]
    end

    Sup -->|"Allowed HTTPS (443) + credential swap"| External["External APIs (GitHub / Copilot, OpenRouter, Gemini)"]
```

> **Note:** On macOS Docker Desktop, enable **Settings → Resources → Network → Enable host networking** so `openshell-supervisor` inside Docker Desktop's VM can reach `openshell-gateway` on `https://127.0.0.1:17670`.

## Goals

- Single native macOS binary (`dotdev`) using the official Docker SDK (no shelling out to the `docker` CLI for core lifecycle ops).
- **Phase 1 workshops:** One reproducible development machine per initialized directory (`ubuntu:26.04` + `curl` + optional `packages:` in `.dotdev.yml`), mounted at `/workspace` and tracked via `.dotdev.lock` + `~/.config/dotdev/state.json`.
- **Singleton OpenShell sandbox:** Zero extra VMs — runs on the same Docker Desktop instance with `policy.yaml` (Landlock, `seccomp`, default-deny egress allowlist) and safe credential registration (hidden prompt / `--from-env` / `--stdin`).
- Clean teardown: `dotdev delete` removes a workshop container and all linked Docker-managed resources; `just openshell-clean` removes OpenShell leftovers without touching Phase 1 containers.

## Commands

### Phase 1 (Per-Directory Workshops)

| Command | Summary |
|---|---|
| `dotdev version` | Print `dotdev` version, commit, and Go/platform info. |
| `dotdev help` | Show usage and command help. |
| `dotdev init` | Verify Docker daemon, register unique name & root path in `~/.config/dotdev/state.json`, and scaffold `.dotdev.lock`, `.env`, `.dotdev.yml`, and `.gitignore`. |
| `dotdev start` | Generate Dockerfile from `.dotdev.yml`, build `ubuntu:26.04` image, start container mounted at `/workspace`, update lockfile and state. |
| `dotdev stop` | Stop the resolved container and update state. |
| `dotdev restart` | Restart the resolved container (preserves container state; does not reload `.dotdev.yml`). |
| `dotdev rebuild` | Validate and reload `.dotdev.yml`/`.env`, rebuild image, and recreate the container (running or stopped). |
| `dotdev exec` | Execute a command inside the resolved container (default workdir `/workspace`). |
| `dotdev shell` | Attach an interactive TTY shell inside the resolved container, landing in `/workspace`. |
| `dotdev delete` | Stop (with `--force`) and remove the container and all linked Docker-managed resources, plus lockfile and state entry. |
| `dotdev list,ls` | Display all tracked containers in a table with live status, ID, image, ports, and root path. |

### OpenShell (Singleton Agent Sandbox)

| Command | Summary |
|---|---|
| `dotdev openshell init` | Verify Docker, download prebuilt `openshell-driver-docker` (`v0.1.12`) if missing, install `openshell` CLI if missing, reuse running gateway or start one, and create `dotdev-openshell`. |
| `dotdev openshell status` | Health-check gateway, singleton sandbox state, local agent image, and registered credential names. |
| `dotdev openshell shell` | Attach an interactive shell inside the singleton sandbox (`openshell sandbox connect`). |
| `dotdev openshell exec [--] <cmd>` | Run a command or harness CLI (e.g., `dotdev openshell exec -- copilot`) with auto-TTY and `-w /workspace`. |
| `dotdev openshell creds set\|list\|remove` | Manage provider credentials safely (hidden prompt, `--from-env`, `--stdin`, `--allow-host`; never raw CLI values). |
| `dotdev openshell config get\|set` | Read/update non-secret settings and regenerate `policy.yaml` / `gateway.toml`. |
| `dotdev openshell stop \| down \| rebuild` | Manage lifecycle of the singleton sandbox and gateway (`--volumes` on `down` removes the workspace volume). |

## Development (`Justfile`)

| Recipe | Summary |
|---|---|
| `just setup` | Download and tidy Go dependencies. |
| `just build` | Build the `dotdev` binary. |
| `just openshell-build-image` | Build the local `dotdev/openshell-agent:latest` image (`docker/openshell-agent.Dockerfile`). |
| `just openshell-clean` | Stop and remove OpenShell leftovers (Homebrew service/formula, config, logs, driver) without touching Phase 1 containers. |
| `just lint` | Run `go vet ./...` (and `golangci-lint` if installed). |
| `just fmt` | Format Go source files (`gofmt -w .`). |
| `just install` | Build and install `dotdev` to `~/.local/bin/dotdev` (overridable via `INSTALL_DIR`). |

## Target Platform

- macOS (Apple Silicon `arm64`, including Rosetta 2 shells, and Intel `amd64`), distributed as a single Go binary.
- Requires [Docker Desktop for Mac](https://docs.docker.com/desktop/setup/install/mac-install/) (enable **Host networking** for OpenShell).
