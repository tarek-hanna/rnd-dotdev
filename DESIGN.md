# `dotdev` Architecture & Design

`dotdev` combines two complementary layers on top of a **single Docker Desktop VM** on macOS:

1. **Phase 1 — Per-directory dev workshops:** lightweight, reproducible `ubuntu:26.04` containers managed directly via the Docker Engine Go SDK.
2. **OpenShell — Shared agent sandbox:** a policy-locked `dotdev-openshell` sandbox managed via the `openshell` CLI for running autonomous AI agent CLIs safely.

Detailed specifications live in [`specs/`](./specs/):
- [`specs/SPEC.md`](./specs/SPEC.md) — Phase 1 lifecycle, resolution rules, labeling, exit codes.
- [`specs/SPEC-V2.md`](./specs/SPEC-V2.md) — isolation & reproducibility alternatives comparison.
- [`specs/SPEC-OPENSHELL.md`](./specs/SPEC-OPENSHELL.md) — shared OpenShell agent sandbox design.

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
        Sup -->|"Landlock + seccomp + allowlist"| Sandbox["dotdev-openshell Sandbox (dotdev/openshell-agent:latest, uid 1000, /workspace)"]
    end

    Sup -->|"Allowed HTTPS (443) + credential swap"| External["External APIs (GitHub / Copilot, OpenRouter, Gemini)"]
```

> **macOS Docker Desktop note:** enable **Settings → Resources → Network → Enable host networking** so `openshell-supervisor` inside Docker Desktop's VM can reach `openshell-gateway` on `https://127.0.0.1:17670`.

## Key Design Decisions

- **Single VM budget:** OpenShell runs via Docker Desktop (`compute_drivers = ["docker"]`) rather than spawning a second hypervisor VM.
- **In-memory Dockerfiles (Phase 1):** `dotdev` generates `ubuntu:26.04` Dockerfiles in memory (`ca-certificates`, `curl`, plus validated `.dotdev.yml` `packages:`) so project repositories stay uncluttered.
- **Dual state tracking (Phase 1):** `.dotdev.lock` stores the plain `container_id` locally (gitignored); `~/.config/dotdev/state.json` maps unique names to IDs and root paths so `--name`/`-n` works from anywhere.
- **Safe deletion:** `dotdev delete` only removes Docker resources labeled `com.dotdev.managed=true` and `com.dotdev.name=<name>` (plus anonymous volumes), never touching host bind mounts.
- **Credential separation (OpenShell):** raw API tokens are never written to `.env`, `.dotdev.yml`, `state.json`, `config.json`, `policy.yaml`, or CLI argv. `dotdev openshell creds set` accepts hidden prompts, `--from-env`, or `--stdin` only.
- **Base image vs runtime CLI provisioning (OpenShell):** the base image (`docker/openshell-agent.Dockerfile`) ships only baseline OSS tooling and `AGENT_CONTEXT.md` (published multi-arch to GHCR for releases, or built locally as `dotdev/openshell-agent:latest` via `just openshell-build-image`). Third-party agent CLIs (`opencode`, `agy`) are installed automatically into `/home/agent` by `dotdev` after sandbox creation as unprivileged `agent` (UID/GID `1000`, no `sudo`) under Landlock and `seccomp`.
