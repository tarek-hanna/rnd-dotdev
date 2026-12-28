# OpenShell Sandbox Environment Context

> **Maintainer note:** Keep this file strictly in sync with `docker/openshell-agent.Dockerfile`.
> Whenever you add or remove tools, paths, or runtime constraints in the Dockerfile, update this file and rebuild with `just openshell-build-image && dotdev openshell rebuild`.

You are running inside an **OpenShell-managed Ubuntu `26.04` sandbox container** (`dotdev-openshell`).

## Runtime Identity & Workspace
- **User:** unprivileged `agent` (UID/GID `1000`). **`sudo` is not installed.**
- **Working directory:** `/workspace` (OpenShell also sets `HOME=/workspace` at runtime; persistent volume for cloned repos and git worktrees).
- **Host isolation:** You do **not** have access to the host macOS filesystem, host Docker socket, or host Tailscale network.

## Preinstalled Tools
- **System / CLI:** `bash`, `ca-certificates`, `curl`, `gh`, `git`, `jq`, `openssh-client`, `rg` (`ripgrep`).
- **Agent CLIs:** `opencode` (`/home/agent/.opencode/bin/opencode`), `agy` (`/home/agent/.local/bin/agy`).
- **Not installed by default:** `docker`, `sudo`, `apt` at runtime (do not attempt package installs requiring root).

## Security & Network Boundaries
- **Filesystem (Landlock):**
  - Read-only: `/usr`, `/lib`, `/proc`, `/dev/urandom`, `/etc`, `/bin`, `/sbin`, `/var/log`.
  - Read-write: `/workspace`, `/tmp`, `/dev/null`, `/home/agent/.cache`, `/home/agent/.local`, `/home/agent/.opencode`, `/home/agent/.config`, `/home/agent/.gemini`, `/home/agent/.copilot`.
- **Network (default-deny L7 HTTPS proxy):**
  - Outbound traffic is allowed **only** on HTTPS port `443` to explicitly allowlisted domains and binaries (`curl`, `gh`, `git`, `opencode`, `agy`).
  - Raw TCP/UDP ports (e.g., `3478`) and unlisted domains are blocked by `openshell-supervisor`.
- **Credentials:** Do not write or ask for raw API tokens inside `/workspace/.env`. Provider credentials are managed externally by the operator via `dotdev openshell creds set`.

## How to Handle Blocked Operations
- Do **not** waste retries on `sudo`, `apt install`, `docker`, or denied outbound hosts.
- Report the **exact** missing binary or denied domain clearly so the operator can either:
  - Add the tool to `docker/openshell-agent.Dockerfile` (and update `docker/AGENT_CONTEXT.md`), or
  - Allowlist the domain via `dotdev openshell config set allow_hosts ...`.
