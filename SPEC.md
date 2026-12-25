# `dotdev` Technical Specification (Draft v0.4)

> **Purpose:** Updated proposal reflecting review feedback from v0.3. Ready for final sign-off before Go implementation begins.

### Changelog (v0.3 → v0.4)
- Added centralized JSON state registry at **`~/.config/dotdev/state.json`** tracking container names, IDs, statuses, host root paths, image, ports, and timestamps.
- Enforced **unique container names** across `~/.config/dotdev/state.json` (and Docker); duplicate names pointing to a different root path fail loudly with the conflicting path.
- Confirmed **`--name` / `-n` is supported on every container command** (`init`, `start`, `stop`, `restart`, `exec`, `shell`, `delete`), allowing any container to be targeted from any host directory using its recorded root path.
- Added **`dotdev ls`** (alias **`list`**) to display all tracked containers in a table with live status reconciled from Docker.

---

## 1. Overview & Non-Goals

### Goals
- Provide a single macOS Go binary (`dotdev`) wrapping the official Docker Engine Go SDK (`github.com/docker/docker/client`) to manage reproducible dev machines.
- Every initialized directory gets its own uniquely named container mounted to `/workspace`, with full freedom to work and install tools inside.
- Use a lightweight `ubuntu:26.04` base image with `curl` preinstalled, plus optional `packages:` in `.dotdev.yml` installed via `apt-get` so environments are reproducible via the CLI.
- Track state in two complementary places: a gitignored `.dotdev.lock` (plain `container_id`) in each project root, and a centralized `~/.config/dotdev/state.json` JSON registry mapping unique names to container IDs, statuses, and host root paths.
- Configure ports, extra volumes, env overrides, shell, and `apt` packages cleanly in `.dotdev.yml`, with `.env` loaded automatically for environment variables.
- Ensure network isolation by default while allowing explicit port publishing.
- Delete cleanly by lockfile ID or `--name`: `dotdev delete` removes the container, all linked Docker-managed artifacts, `.dotdev.lock`, and its state entry.

### Non-Goals (for v1)
- Multi-container orchestration (use Docker Compose for that).
- Remote Docker daemon management or SSH context provisioning.
- Windows/Linux packaging (Go code stays portable, v1 targets macOS `arm64`/`amd64`).

---

## 2. Architecture & Proposed Project Layout

```text
rnd-dotdev/
├── cmd/
│   └── dotdev/
│       └── main.go              # Entrypoint
├── internal/
│   ├── cli/                     # Command wiring (Cobra) & flag parsing
│   ├── docker/                  # Docker SDK client wrapper (ping, build, container, network, exec, attach)
│   ├── dockerfile/              # On-the-fly lightweight ubuntu:26.04 Dockerfile generator
│   ├── config/                  # .dotdev.yml parser, .env loader, naming/resolution
│   ├── state/                   # Centralized ~/.config/dotdev/state.json JSON registry (atomic writes + locking)
│   ├── lockfile/                # .dotdev.lock read/write/remove + .gitignore updater
│   └── version/                 # Build-time ldflags version metadata
├── go.mod
├── go.sum
├── Justfile
├── README.md
└── SPEC.md
```

**Key dependencies (minimal):**
- `github.com/spf13/cobra` — subcommands, flags, generated `help`.
- `github.com/docker/docker` — Docker Engine API client & tar build context helpers.
- `github.com/docker/go-connections` — port bindings and NAT parsing.
- `gopkg.in/yaml.v3` — `.dotdev.yml` parsing.
- `golang.org/x/term` — raw terminal mode for `dotdev shell` (`SIGWINCH` resize handling).

---

## 3. File Conventions

### 3.1 Files in Working Directory (created/managed by `dotdev init`)
| File | Gitignored? | Format | Purpose |
|---|---|---|---|
| `.dotdev.lock` | Yes | Plain text (single line: `<container_id>`) | Created empty by `init`; populated with `container_id` by `start`; removed by `delete`. |
| `.env` | Yes | `KEY=VALUE` lines | Runtime environment variables injected into the container. |
| `.dotdev.yml` | No | YAML | Declarative overrides for the dev machine (ports, volumes, extra env, shell, base image). |
| `.gitignore` | No | Text | `init` ensures `.dotdev.lock` and `.env` are present without duplicating entries. |

### 3.2 Example `.dotdev.yml`

```yaml
# Optional; defaults shown below
image: ubuntu:26.04
shell: /bin/bash

# Extra apt packages installed on build (curl is always installed by default)
packages:
  # - git
  # - vim
  # - build-essential

# Extra environment variables (merged with .env; .env takes precedence unless overridden by CLI flags)
env:
  DEV_MODE: "1"

# Port mappings (bound to 127.0.0.1 by default; use 0.0.0.0:host:container to expose externally)
ports:
  # - "3000:3000"
  # - "8080:80"

# Extra volumes / storage (the current working directory is always mounted to /workspace)
volumes:
  # - "dotdev-apt-cache:/var/cache/apt"
  # - "/Users/you/.ssh:/root/.ssh:ro"
```

> **Note:** Since `.dotdev.yml` replaces `dockerfile.override`, there is no home-directory override file to maintain or parse. All overrides live declaratively in `.dotdev.yml` so the environment stays reproducible from the repo/directory alone.

### 3.3 Centralized State Registry (`~/.config/dotdev/state.json`)
- Path: `$HOME/.config/dotdev/state.json` (parent directory `~/.config/dotdev` created with `0700` if missing; written atomically via temp file + rename so state never corrupts on interruption).
- Format: JSON object keyed by unique container name:

```json
{
  "version": 1,
  "containers": {
    "my-app": {
      "name": "my-app",
      "container_id": "a1b2c3d4e5f6...",
      "path": "/Users/tarek/work/my-app",
      "status": "running",
      "image": "dotdev/my-app:latest",
      "network": "dotdev-net-my-app",
      "ports": ["127.0.0.1:3000:3000"],
      "created_at": "2026-12-24T16:55:00Z",
      "updated_at": "2026-12-24T16:56:00Z"
    }
  }
}
```

- **Uniqueness rule:** Container names are unique keys in `containers`. Attempting `init` or `start` with a name already registered to a *different* `path` fails with an error showing the existing root path and suggesting `--name <other>` or `dotdev delete --name <name>`.
- **Live reconciliation:** Docker is the source of truth for live status (`running`, `stopped`, `missing`). Commands like `ls` and lifecycle operations reconcile the registry against the Docker daemon and persist updated statuses back to `~/.config/dotdev/state.json`.
- **Possible `status` values:** `initialized` (created by `init`, not yet started), `running`, `stopped`, `missing` (registered in state, container removed externally).

---

## 4. On-the-Fly Dockerfile Generation

When `dotdev start` runs (or `--rebuild`):
1. Generate an in-memory tar build context containing the `Dockerfile` (no leftover `Dockerfile` in the working directory unless `--write-dockerfile` is passed for inspection).
2. Minimal, lightweight `ubuntu:26.04` template with `curl` built in and optional `.dotdev.yml` `packages:`:
   ```dockerfile
   FROM ubuntu:26.04
   ENV DEBIAN_FRONTEND=noninteractive
   RUN apt-get update \
       && apt-get install -y --no-install-recommends ca-certificates curl <extra-packages> \
       && rm -rf /var/lib/apt/lists/*
   WORKDIR /workspace
   CMD ["sleep", "infinity"]
   ```
   - `image` from `.dotdev.yml` replaces `ubuntu:26.04` if configured.
   - `curl` (plus `ca-certificates` so HTTPS works cleanly) is always included as part of `dotdev`'s baseline image.
   - Any additional packages listed in `.dotdev.yml` under `packages:` (e.g., `git`, `vim`, `jq`) are appended to the `apt-get install` line, deduplicated and validated against safe package name characters (`^[a-z0-9][a-z0-9+.-]*$`).
   - Apt lists are removed in the same layer to keep the image lightweight.
3. Tag image deterministically as `dotdev/<sanitized-name>:latest`.
4. Label image with `com.dotdev.managed=true` and `com.dotdev.name=<name>` so `dotdev delete` (by ID or `--name`) can locate and clean it up reliably.

---

## 5. Container Naming & Resolution Rules

### Naming (on `init` and `start`)
1. If `--name` / `-n` is provided: use it (sanitized to valid Docker name characters `[a-zA-Z0-9][a-zA-Z0-9_.-]*`).
2. Otherwise: derive from the basename of `cwd` (lowercased, invalid chars replaced with `-`).
3. Validate uniqueness against `~/.config/dotdev/state.json`:
   - If the name already exists with the **same** absolute `path`: OK (idempotent reuse).
   - If the name already exists with a **different** absolute `path`: exit `1` with an error showing the conflicting path and suggesting `--name <other>` or `dotdev delete --name <name>`.

### Resolution (shared helper for `start`, `stop`, `restart`, `exec`, `shell`, `delete`)
Every container command accepts `-n` / `--name`:
1. If `--name` / `-n` is explicitly passed:
   - Look up `<name>` in `~/.config/dotdev/state.json` to retrieve its `container_id` and root `path`.
   - If missing from state, fall back to looking up the container by name in Docker daemon.
   - If not found in either: exit `1` with an actionable error.
   - *Benefit:* Calling `dotdev start --name my-app` from *any* directory reads `/Users/.../my-app/.dotdev.yml` and `.env`, and mounts `my-app`'s root path into `/workspace`.
2. Else check for `.dotdev.lock` in `cwd`:
   - If present and non-empty: look up container by that `container_id` via Docker SDK (and match its entry in `~/.config/dotdev/state.json`).
   - If stale (container removed externally): report clearly and suggest running `dotdev start` or `dotdev delete`.
3. Else check if `cwd` matches a `path` in `~/.config/dotdev/state.json`:
   - If found: use that entry (handles the case where `init` ran and `.dotdev.lock` is still empty).
4. Else: exit non-zero with an actionable error:
   ```text
   error: no container found for /path/to/dir and no --name/-n provided.
   Run `dotdev init && dotdev start` here, or pass --name <container>.
   ```

---

## 6. Network Isolation, Ports, Volumes & Env

- **Network isolation:**
  - On `start`, ensure a dedicated user-defined bridge network exists: `dotdev-net-<name>` (labeled `com.dotdev.managed=true`, `com.dotdev.name=<name>`).
  - Keeps the dev machine isolated from other Docker containers on the default bridge while still supporting published host ports and outbound internet (e.g., `apt update`, `git clone`, `curl`).
- **Workdir & Volumes:**
  - Current working directory (`cwd`) is **always** bind-mounted to `/workspace` (read-write).
  - Additional volumes (named volumes or host bind mounts) are added from `.dotdev.yml` and/or `-v` / `--volume` flags on `start`.
- **Ports:**
  - Configured via `.dotdev.yml` and/or `-p` / `--publish` flags on `start`.
  - Default bind address is `127.0.0.1` for macOS laptop safety; specify `0.0.0.0:<host>:<container>` to expose on all interfaces.
- **Environment variables:**
  - Precedence (lowest to highest):
    1. Image `ENV`
    2. `.dotdev.yml` `env:` map
    3. `.env` file (parsed literally as `KEY=VALUE`, never shell-evaluated)
    4. Optional CLI `-e KEY=VAL` flags

---

## 7. CLI Command Specifications

### `dotdev version`
Prints version, git commit, build date, Go version, and `GOOS/GOARCH`.

### `dotdev help [command]`
Displays usage, flags, and examples for all commands or a specific subcommand.

### `dotdev init [-n|--name <name>]`
1. Connect to Docker daemon via `client.FromEnv` + API version negotiation and call `Ping()`.
2. If Docker daemon is unreachable:
   - Print setup instructions pointing to official docs:
     - `https://docs.docker.com/desktop/setup/install/mac-install/`
     - `https://docs.docker.com/engine/install/`
   - Exit `1` without creating files.
3. Determine container name (`--name` or basename of `cwd`) and enforce uniqueness in `~/.config/dotdev/state.json` against other root paths.
4. Create empty `.dotdev.lock` in `cwd` if it does not exist.
5. Ensure `.gitignore` contains `.dotdev.lock` and `.env` (no duplicates).
6. Create starter `.env` in `cwd` if missing (commented template, never overwriting).
7. Create starter `.dotdev.yml` in `cwd` if missing — a ready-to-use template with commented-out instructions and examples for `image`, `shell`, `packages`, `env`, `ports`, and `volumes` (matching Section 3.2, never overwriting an existing file).
8. Record entry in `~/.config/dotdev/state.json` with `name`, `path` (`cwd`), `container_id: ""`, `status: "initialized"`, and timestamps.

### `dotdev start [-n|--name <name>] [-p|--publish <spec>...] [-v|--volume <spec>...] [-e|--env <K=V>...] [--rebuild] [--verbose]`
1. Verify Docker daemon is running.
2. Resolve target container and root `path` (if `--name` is passed from another directory, use its recorded `path` from `~/.config/dotdev/state.json`; otherwise use `cwd`). Enforce unique name if creating a new entry.
3. Check current container state:
   - Running (and not `--rebuild`): report already running, sync `~/.config/dotdev/state.json`, and exit `0`.
   - Stopped (and not `--rebuild`): start it, ensure `.dotdev.lock` in root `path` has `container_id`, update `~/.config/dotdev/state.json` (`status: "running"`), exit `0`.
   - `--rebuild`: perform full delete of old container/resources (respecting host bind mounts), then rebuild and start fresh.
4. Read `<root>/.dotdev.yml` (if present) and `<root>/.env` (if present).
5. Generate Dockerfile in memory and build image `dotdev/<name>:latest`.
6. Ensure dedicated network `dotdev-net-<name>` exists.
7. Create container with:
   - Bind mount: `<root>:/workspace`
   - WorkingDir: `/workspace`
   - Labels: `com.dotdev.managed=true`, `com.dotdev.name=<name>`, `com.dotdev.workdir=<root>`
   - Network, ports, extra volumes, merged env.
8. Start container, write plain `container_id` to `<root>/.dotdev.lock`, and update `~/.config/dotdev/state.json` (`container_id`, `status: "running"`, `image`, `network`, `ports`, `updated_at`).
9. Print container name, short ID, image, and `/workspace` mount confirmation.

### `dotdev stop [-n|--name <name>] [-t|--timeout <seconds>]`
1. Resolve container (via `--name`, `.dotdev.lock`, or `cwd` in state).
2. If already stopped: sync state, print status, and exit `0`.
3. Call `ContainerStop` with timeout (default `10s`).
4. Update `~/.config/dotdev/state.json` to `status: "stopped"`. Preserves container and `.dotdev.lock`.

### `dotdev restart [-n|--name <name>] [-t|--timeout <seconds>]`
1. Resolve container (via `--name`, `.dotdev.lock`, or `cwd` in state).
2. Call `ContainerRestart` with timeout (default `10s`).
3. Update `~/.config/dotdev/state.json` to `status: "running"`.
4. Preserves container, filesystem changes inside it, and `.dotdev.lock` (use `dotdev rebuild` to reload `.dotdev.yml`/`.env` or rebuild the image).

### `dotdev rebuild [-n|--name <name>] [-p|--publish <spec>...] [-v|--volume <spec>...] [-e|--env <K=V>...] [--verbose]`
1. Dedicated command for rebuilding (works whether the container is running, stopped, or missing).
2. Validates `<root>/.dotdev.yml`, `<root>/.env`, ports, volumes, and generated Dockerfile **before** removing any existing container.
3. Removes the existing container and its `com.dotdev.managed=true` resources (never touching host bind-mounted files).
4. Rebuilds the image, ensures network/volumes, creates and starts a fresh container mounted at `/workspace`, and updates `.dotdev.lock` and `~/.config/dotdev/state.json`.

### `dotdev exec [-n|--name <name>] [-w|--workdir <path>] [-e KEY=VAL...] [-i] [-t] [--] <cmd> [args...]`
1. Resolve container; error if stopped (suggest `dotdev start`).
2. Create exec instance with default `WorkingDir: /workspace`.
3. Attach streams (using `stdcopy.StdCopy` when non-TTY).
4. Exit with the exact exit code of the executed command.

### `dotdev shell [-n|--name <name>] [-s|--shell <path>]`
1. Resolve container; error if stopped.
2. Verify stdin is a TTY.
3. Pick shell: `--shell` > `.dotdev.yml` `shell` > `/bin/bash` (fallback to `/bin/sh`).
4. Create interactive exec with `WorkingDir: /workspace`, `Tty: true`, `TERM` forwarded.
5. Switch local terminal to raw mode (`term.MakeRaw`), defer restore, handle `SIGWINCH` resize events.
6. Proxy stdin/stdout until shell exits and propagate its exit code.

### `dotdev delete [-n|--name <name>] [-f|--force]`
Goal: **Delete the container and everything Docker-managed that it is linked to**, whether resolved from `.dotdev.lock` (by `container_id`) or from `--name`/`-n`, without ever deleting host files.
1. Resolve container (`.dotdev.lock`, `--name`/`-n`, or `cwd` state entry).
2. If running and `--force` is not set: error suggesting `dotdev stop` or `dotdev delete --force`.
3. Inspect container before deletion and capture its linked identifier `<name>` (`com.dotdev.name` label or container name), `<id>`, and root `path`:
   - Attached named volumes labeled `com.dotdev.managed=true` (and matching `com.dotdev.name=<name>`).
   - Attached network (`dotdev-net-<name>`, labeled `com.dotdev.managed=true`, `com.dotdev.name=<name>`).
   - Image (`dotdev/<name>:latest`, labeled `com.dotdev.managed=true`, `com.dotdev.name=<name>`).
4. Remove container with `RemoveVolumes: true` (deletes anonymous volumes) and `Force: <flag>`.
5. Remove any remaining managed named volumes matching `com.dotdev.managed=true` and `com.dotdev.name=<name>` (never touches host bind mounts like `<root>` or externally created volumes).
6. Remove the managed network `dotdev-net-<name>` (if no other containers remain attached).
7. Remove the managed image `dotdev/<name>:latest` (if no other containers reference it).
8. Remove `<root>/.dotdev.lock` if it matches the deleted `container_id` (or is empty for that `initialized` entry).
9. Remove the entry from `~/.config/dotdev/state.json`.
10. Print a concise summary of every removed resource (container, volumes, network, image, lockfile, state entry).

### `dotdev ls` (alias: `dotdev list`)
1. Load `~/.config/dotdev/state.json`.
2. Reconcile every entry against the Docker daemon (if Docker is reachable) to display live `status` (`running`, `stopped`, `initialized`, or `missing`).
   - If Docker is unreachable, still print the cached table with a warning note on `stderr`.
3. Print an aligned table via `text/tabwriter`, sorted by container name:
   ```text
   NAME      ID            STATUS       IMAGE                 PORTS              PATH
   my-app    a1b2c3d4e5f6  running      dotdev/my-app:latest  127.0.0.1:3000     /Users/tarek/work/my-app
   api       -             initialized  -                     -                  /Users/tarek/work/api
   ```
4. If no containers are registered, print `No dotdev containers found. Run \`dotdev init\` in a directory to get started.`.

---

## 8. Error Handling & Exit Codes

| Exit Code | Meaning |
|---|---|
| `0` | Success (including idempotent `start` on running / `stop` on stopped). |
| `1` | Runtime error (Docker unreachable, missing lockfile & name, container not running, running container on `delete` without `--force`). |
| `2` | CLI usage / flag error. |
| `*` | `dotdev exec` / `dotdev shell` propagate the remote command's exit code directly. |

---

## 9. Security Considerations

- **Loopback port binding by default**: `3000:3000` binds to `127.0.0.1:3000`.
- **No Docker socket mounted into the container**: prevents trivial host escalation.
- **Safe `.env` parsing**: literal `KEY=VALUE` pairs only; no shell expansion.
- **Safe deletion**: `delete` only removes Docker-managed resources labeled `com.dotdev.managed=true` (plus anonymous volumes) and **never** deletes host bind-mounted paths.
- **Git hygiene**: `.dotdev.lock` and `.env` ensured in `.gitignore`.

---

## 10. Development Workflow & Install (`Justfile`, macOS)

Development tasks are managed via a `Justfile` with the following recipes:

| Recipe | Purpose |
|---|---|
| `just setup` | Download and tidy Go module dependencies (`go mod download` & `go mod tidy`). |
| `just build` | Compile the `dotdev` binary with build-time version ldflags. |
| `just lint` | Run static checks (`go vet ./...` and `golangci-lint run` if installed). |
| `just fmt` | Format Go source files (`gofmt -w .`). |
| `just install` | Build and install `dotdev` locally on macOS (`/usr/local/bin/dotdev` or configurable `INSTALL_DIR`, e.g., `~/.local/bin`). |

```bash
go build -ldflags "-X dotdev/internal/version.Version=0.1.0" -o dotdev ./cmd/dotdev
install -m 755 dotdev /usr/local/bin/dotdev   # or ~/.local/bin/dotdev
```

---

## 11. Resource Labeling Convention & Final Sign-Off

Every Docker resource created by `dotdev` carries consistent labels so lookup and teardown work identically whether targeted by `.dotdev.lock` (`container_id`) or by `--name` / `-n`:

| Resource | Naming Pattern | Labels |
|---|---|---|
| Container | `<name>` | `com.dotdev.managed=true`, `com.dotdev.name=<name>`, `com.dotdev.workdir=<cwd>` |
| Image | `dotdev/<name>:latest` | `com.dotdev.managed=true`, `com.dotdev.name=<name>` |
| Network | `dotdev-net-<name>` | `com.dotdev.managed=true`, `com.dotdev.name=<name>` |
| Named Volume *(created by dotdev)* | `<volume-name>` | `com.dotdev.managed=true`, `com.dotdev.name=<name>` |

### Final confirmation before implementation
- Default user inside the container: `root` (simplest for a dev machine where you install tools freely, works cleanly on Docker Desktop for Mac).
- Everything else from v0.1–v0.3 is resolved. Say the word (or flag any final tweak) and we will begin implementing the Go CLI!
