# OpenShell Sandbox Environment Context

> **Maintainer note:** Keep this file strictly in sync with `docker/openshell-agent.Dockerfile`.
> Whenever you add or remove tools, paths, or runtime constraints in the Dockerfile, update this file and run `just openshell-build-image && dotdev rebuild`.

You are running inside an **OpenShell-managed Ubuntu `26.04` sandbox container** created by `dotdev`.

## Runtime Identity & Workspace

- **User:** unprivileged `agent` (UID/GID `1000`). **`sudo` is not installed.**
- **Working directory:** `/workspace` (OpenShell also sets `HOME=/workspace` at runtime).
- **Persistent volumes:**
  - `/workspace/projects` — cloned repositories and git worktrees (persists across `dotdev rebuild`).
  - `/workspace/config` — agent sessions and CLI config (`opencode`, `opencode-data`, `gemini`, `antigravity`, `copilot`, `gh`).
- **Host isolation:** You do **not** have access to the host macOS filesystem, host Docker socket, or host Tailscale network.

## Preinstalled Tools

- **System / CLI:** `bash`, `ca-certificates`, `curl`, `gh`, `git`, `jq`, `openssh-client`, `rg` (`ripgrep`).
- **Agent CLIs:** `opencode` (`/home/agent/.opencode/bin/opencode`), `agy` (`/home/agent/.local/bin/agy`), `copilot` (`/home/agent/.local/bin/copilot`).
- **Not available at runtime:** `docker`, `sudo`, and root `apt install` (do not attempt package installs requiring root).

## Security & Network Boundaries

- **Filesystem (Landlock):**
  - Read-only: `/usr`, `/lib`, `/proc`, `/dev/urandom`, `/etc`, `/bin`, `/sbin`, `/var/log`.
  - Read-write: `/workspace`, `/tmp`, `/dev/null`, `/dev/ptmx`, `/dev/pts`, `/home/agent`.
- **Network (default-deny L7 HTTPS proxy):**
  - Outbound traffic is allowed **only** on HTTPS port `443` to explicitly allowlisted domains and binaries (`curl`, `gh`, `git`, `opencode`, `agy`, `copilot`, plus any workspace additions in `.dotdev.yml`).
  - Raw TCP/UDP ports and unlisted domains are blocked by `openshell-supervisor`.
- **Credentials:** Do not write or ask for raw API tokens inside `/workspace/.env`. Provider credentials are managed externally by the operator via `dotdev creds set`.

## How to Handle Blocked Operations

- Do **not** waste retries on `sudo`, `apt install`, `docker`, or denied outbound hosts.
- Report the **exact** missing binary or denied domain clearly so the operator can add it to `.dotdev.yml` (`packages:`, `network.allow_hosts:`, or `network.binaries:`) or run `dotdev config set allow_hosts ...`.
