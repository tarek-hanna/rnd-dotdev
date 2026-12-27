# `dotdev openshell` Technical Specification (Draft v0.1)

> **Purpose:** Focused specification for adding a **shared, policy-locked NVIDIA OpenShell agent sandbox** managed via `dotdev openshell <subcommand>`, running on top of your existing Docker Desktop (**zero extra VMs**).
> Complementary to [SPEC.md](./SPEC.md) (Phase 1 free-form per-directory dev workshops) and [SPEC-V2.md](./SPEC-V2.md) (landscape comparison).
> **No Go implementation yet**—review and critique Section 10 before coding.

---

## 1. Goals & Non-Goals

### Goals
- Keep **one VM total** on macOS: reuse existing Docker Desktop (`compute_drivers = ["docker"]`).
- Keep `dotdev` Phase 1 completely untouched for free-form per-directory dev workshops (`root`, `apt`, ports, volumes).
- Add a **shared OpenShell sandbox** (`dotdev-openshell`) as a dedicated agentic shell containing **GitHub Copilot CLI**, **OpenCode**, and **Antigravity CLI (`agy`)**.
- Build our own **agent sandbox Docker image** and **`dotdev` binary locally** via `Justfile` recipes.
- Protect credentials with OpenShell's **opaque placeholder + supervisor swap** model (zero raw tokens in `/workspace/.env`, `.dotdev.yml`, `state.json`, or shell history).
- Provide one unified CLI UX: `dotdev openshell init|status|shell|creds|config|stop|down|rebuild`.

### Non-Goals (for v1)
- Running multiple OpenShell sandboxes per project (one shared sandbox only to preserve Mac resources).
- Replacing Docker Desktop or running nested Docker-in-sandbox.
- Routing normal `dotdev` v1 containers through OpenShell.
- Passing raw API token values on the command line (avoiding shell history / `ps` leaks).

---

## 2. High-Level Architecture

```text
macOS Host
├── dotdev binary (built & installed locally via `just install`)
├── Docker Desktop (single Linux VM; no extra hypervisor)
│   ├── OpenShell Gateway (Docker Compose, port 127.0.0.1:8080, compute_drivers=["docker"])
│   │   ├── ~/.config/dotdev/openshell/docker-compose.yml
│   │   ├── ~/.config/dotdev/openshell/gateway.toml
│   │   └── ~/.config/dotdev/openshell/policy.yaml
│   ├── OpenShell Supervisor (trusted side: DNS/TCP fence, endpoint allowlist, credential swap)
│   └── Shared Sandbox: `dotdev-openshell`
│       ├── Image: `dotdev/openshell-agent:latest` (built locally via `just openshell-build-image`)
│       ├── User: unprivileged `agent` (no `sudo`, Landlock + seccomp)
│       ├── Tools: git, curl, ca-certificates, Copilot CLI, OpenCode, Antigravity CLI (`agy`)
│       └── Workspace: persistent named volume `dotdev-openshell-workspace` (repos + git worktrees)
└── Phase 1 `dotdev` v1 containers (unchanged, isolated per directory)
```

---

## 3. Local Build Artifacts & `Justfile` Recipes

Everything is built locally on your Mac via `Justfile`:

| Recipe | Purpose |
|---|---|
| `just setup` | Download and tidy Go module dependencies. |
| `just build` | Compile the `dotdev` binary with version/commit ldflags. |
| `just openshell-build-image` | Build `dotdev/openshell-agent:latest` locally from `docker/openshell-agent.Dockerfile` (baking `git`, `curl`, `ca-certificates`, Copilot CLI, OpenCode, and Antigravity CLI into `/usr/local/bin` for unprivileged execution). |
| `just lint` | Run `go vet ./...` (and `golangci-lint` if installed). |
| `just fmt` | Format Go files (`gofmt -w .`). |
| `just install` | Build `dotdev` and install it into `~/.local/bin/dotdev`. |

### Build-Time vs Runtime Separation
Because OpenShell intentionally blocks `sudo`/privilege escalation at **runtime**:
- **Build time (`just openshell-build-image`):** runs as `root` inside the Dockerfile to install `ca-certificates`, `curl`, `git`, Node/Bun (if required by Copilot/OpenCode), and all three agent CLIs into system paths (`/usr/local/bin`).
- **Runtime (OpenShell sandbox):** drops to an unprivileged `agent` user with Landlock restricting writes to `/workspace` and `~/.config`/`~/.cache` scratch dirs, plus `seccomp` blocking privilege escalation.

---

## 4. Files Managed on Host (`~/.config/dotdev/openshell/`)

Created/managed by `dotdev openshell init` (directory mode `0700`):

| File | Purpose |
|---|---|
| `docker-compose.yml` | Runs the OpenShell gateway locally, bound to `127.0.0.1:8080`, using the host Docker socket (`unix:///var/run/docker.sock`) with `compute_drivers = ["docker"]`. |
| `gateway.toml` | Gateway configuration (`compute_drivers = ["docker"]`, loopback listener, log level). |
| `policy.yaml` | Declarative OpenShell policy (filesystem Landlock paths, network egress allowlist, provider credential mappings—**never** raw secret values). |
| `config.json` | Small local metadata (sandbox name, image tag, default policy path, registered credential *names* only—never secret values). |

> **Security rule:** No raw API key or token is ever written to `policy.yaml`, `config.json`, `state.json`, `.dotdev.yml`, or `.env`.

---

## 5. Default Policy (`policy.yaml`)

- **Filesystem (Landlock):**
  - Read-only: system paths (`/usr`, `/lib`, `/etc`, `/bin`, `/sbin`).
  - Read-write: `/workspace` (persistent named volume for cloned repos/worktrees), `/tmp`, `/dev/null`, `/home/agent/.cache`, `/home/agent/.local`, `/home/agent/.opencode`, `/home/agent/.config`.
- **Process:**
  - Unprivileged `agent` user; `sudo` and dangerous syscalls blocked via `seccomp`.
- **Network (default-deny egress via `openshell-supervisor`):**
  - Explicit domain allowlist covering only the endpoints needed by the three CLIs + git:
    - GitHub / Copilot (`github.com`, `api.github.com`, `api.githubcopilot.com`, `copilot-proxy.githubusercontent.com`)
    - OpenRouter (`openrouter.ai`)
    - Google / Gemini / Antigravity (`generativelanguage.googleapis.com`, and exact endpoints confirmed during setup)
    - Package registries (optional toggle via `dotdev openshell config set allow_registries true|false`)
- **Credentials:**
  - Each registered key is bound to its **approved target domain(s)** so a prompt injection can't exfiltrate `OPENROUTER_API_KEY` to an arbitrary host.

---

## 6. Credential Management Contract

To avoid leaking secrets in shell history (`fish_history` / `zsh_history`) or `ps`, raw `--creds KEY=VALUE` flags are **not** supported by default.

### Commands
- **`dotdev openshell creds set <KEY>`** — prompts interactively with hidden terminal input (`term.ReadPassword`).
- **`dotdev openshell creds set <KEY> --from-env`** — reads `<KEY>` from the host environment (`os.LookupEnv`) and forwards it directly to OpenShell's credential store. Fails loudly if unset.
- **`dotdev openshell creds set <KEY> --stdin`** — reads value from stdin (ideal for `op read ... | dotdev openshell creds set ... --stdin` or macOS Keychain `security find-generic-password -w`).
- **`dotdev openshell creds set <KEY> --allow-host <domain>`** — optionally binds the credential to specific approved outbound endpoint(s).
- **`dotdev openshell creds list`** — prints configured credential **names** and allowed host mappings (never values).
- **`dotdev openshell creds remove <KEY>`** — removes the credential from OpenShell's store and updates `config.json` metadata.

---

## 7. CLI Command Surface

| Command | Behavior |
|---|---|
| `dotdev openshell init` | Verify Docker Desktop 28.0+ is running; if the `openshell` CLI is not found in `PATH` (or standard macOS/local bin paths), install it automatically using the proper OS/arch method (`brew install openshell` on macOS when Homebrew is available, or `https://raw.githubusercontent.com/ai-openshell/openshell/main/install.sh`). Verify `dotdev/openshell-agent:latest` exists locally (or prompt to run `just openshell-build-image`). Write Compose/gateway/policy files under `~/.config/dotdev/openshell/`, start the gateway, verify health, and create (or start) the `dotdev-openshell` sandbox. |
| `dotdev openshell status` | Health-check gateway connectivity (`openshell status`), supervisor state, sandbox state (`running`/`stopped`/`missing`), local agent image presence, and registered credential **names**. |
| `dotdev openshell shell` | Attach an interactive TTY shell into the `dotdev-openshell` sandbox (lands in `/workspace`). Auto-starts the sandbox if stopped. |
| `dotdev openshell exec [-w\|--workdir <path>] [--no-tty] [--] <cmd> [args...]` | Run a command or interactive harness CLI directly from the host terminal inside the sandbox (e.g. `dotdev openshell exec -- copilot`, `dotdev openshell exec -- opencode`, `dotdev openshell exec -w /workspace/my-app -- agy`). Auto-starts the sandbox if stopped, defaults workdir to `/workspace`, auto-attaches an interactive TTY when stdin is a terminal (disable with `--no-tty` for pipes/scripts), forwards `TERM` + resize signals, and propagates the exit code. |
| `dotdev openshell creds set\|list\|remove` | Manage provider credentials safely (Section 6). |
| `dotdev openshell config show` / `get <key>` / `set <key> <val>` | Show all config keys and current values, or read/update non-secret settings (`image`, `gateway_port`, `allow_hosts`, `allow_registries`, `workspace_volume`, `sandbox_name`) in `config.json` / `policy.yaml`. Automatically hot-applies updated network policy to the running sandbox when `allow_hosts` or `allow_registries` changes. |
| `dotdev openshell stop` | Stop the sandbox (gateway stays up). |
| `dotdev openshell down` | Stop and remove the sandbox and gateway Compose stack (preserves `dotdev-openshell-workspace` volume unless `--volumes` is passed). |
| `dotdev openshell rebuild` | Stop/remove the sandbox and recreate it from the latest locally built `dotdev/openshell-agent:latest` and current `policy.yaml` (preserves `/workspace` volume and credentials). |

### Integration with Existing Commands
- `dotdev list,ls` stays strictly focused on Phase 1 containers (no OpenShell footer); use `dotdev openshell status` for OpenShell health.
- Zero breaking changes to any Phase 1 command (`init`, `start`, `stop`, `restart`, `rebuild`, `exec`, `shell`, `delete`).

---

## 8. Error Handling & Prerequisites

- **Docker Desktop unreachable:** reuse existing official Docker install docs error helper.
- **Port `8080` already in use:** fail loudly on `init` with a hint to run `dotdev openshell config set gateway_port <port>`.
- **`openshell` CLI missing:** print the official install instructions (`https://github.com/NVIDIA/OpenShell`) and exit `1`.
- **Agent image missing:** fail loudly on `init`/`rebuild` telling the user to run `just openshell-build-image`.

---

## 9. Planned Package Layout Delta

```text
rnd-dotdev/
├── docker/
│   └── openshell-agent.Dockerfile   # Local agent sandbox image (Copilot, OpenCode, agy)
├── internal/
│   ├── openshell/
│   │   ├── client.go                # Wrapper around `openshell` CLI & gateway health checks
│   │   ├── config.go                # ~/.config/dotdev/openshell/ file & policy.yaml generator
│   │   └── creds.go                 # Hidden prompt / --from-env / --stdin helpers
│   └── cli/
│       └── openshell.go             # `dotdev openshell` Cobra command tree
├── Justfile                         # Add `openshell-build-image` recipe
├── SPEC-OPENSHELL.md                # This spec
└── ...
```

---

## 10. Self-Critique & Open Risks (Please Review!)

These are the sharpest real-world issues with this design before we write a line of code:

1. **All 3 CLIs require verifying exact API endpoints & auth flows:**
   - OpenRouter is straightforward (single Bearer token to `openrouter.ai`).
   - **GitHub Copilot CLI** and **Antigravity CLI (`agy`)** often use **OAuth / device-code flows** or refresh tokens stored in `~/.config/...` rather than a single static API key—and may talk to multiple endpoints (auth, telemetry, inference).
   - *Risk:* If a CLI uses OAuth or writes a refresh token to disk, OpenShell's opaque header swap alone may not cover it cleanly. We should verify each CLI's auth mode (API key vs OAuth) and exact outbound hostnames before locking down `policy.yaml`.

2. **Image build reproducibility & licensing/distribution for `agy`, Copilot CLI, and OpenCode:**
   - Building locally via `just openshell-build-image` avoids redistribution concerns—great!
   - *Risk:* Some proprietary CLIs download arch-specific binaries or require login at install/update time; `docker/openshell-agent.Dockerfile` must target `linux/arm64` cleanly on Apple Silicon and pin versions (or expose build args) so `just openshell-build-image` stays repeatable.

3. **Gateway running in Docker Compose vs host `brew services`:**
   - Running the gateway inside Docker Compose (`docker-compose.yml`) mounts `/var/run/docker.sock` **into the gateway container**. That's standard for OpenShell's Docker driver, *and* the gateway is the trusted component—not the sandbox.
   - *Critique:* Verify whether OpenShell's official `deploy/docker/` Compose setup works seamlessly on macOS Docker Desktop 28.0+ (socket path, mTLS certs, and `host.docker.internal` callbacks) vs installing the gateway via `brew services`. Supporting Compose first is clean, but we should test the exact `deploy/docker/` contract first.

4. **Shared workspace blast radius inside the sandbox:**
   - Because there's **one** shared sandbox, all repos cloned into `/workspace` live side by side. An agent working in `/workspace/repo-a` can read/edit `/workspace/repo-b` unless you isolate them further.
   - *Mitigation:* Accept that trade-off consciously for resource savings, or keep sensitive repos out of the shared workspace.

5. **`dotdev openshell` CLI dependency:**
   - Unlike Phase 1 (pure Go Docker SDK), `dotdev openshell` shells out to the `openshell` binary. We should pin/check a minimum compatible `openshell` version in `status` and `init`.

6. **Cross-cutting question — `dotdev` binary build inside `Justfile`:**
   - Right now `dotdev openshell` is managed inside the same `dotdev` binary (`internal/cli/openshell.go`). That keeps everything in one tool and one `just install`, which is ideal.

---

## 11. Next Steps
1. Resolve the critique points above (especially auth modes for **Copilot CLI**, **OpenCode**, and **Antigravity CLI**).
2. Confirm exact `Justfile` recipe name (`openshell-build-image`) and Compose vs Homebrew gateway preference.
3. Approve `SPEC-OPENSHELL.md` and begin implementation.
