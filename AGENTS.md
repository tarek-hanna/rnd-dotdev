# AGENTS.md — `dotdev` Developer & Agent Guide

This guide captures the architecture, design decisions, conventions, build/test workflow, and hard-won macOS/OpenShell gotchas for developing and maintaining `dotdev`.

## 1. Repository Overview

`dotdev` is a Go CLI (macOS-targeted, Apple Silicon `arm64` & Intel `amd64`) with two complementary layers sharing **one** Docker Desktop VM:

1. **Phase 1 — Per-directory dev workshops (`internal/docker`, `internal/dockerfile`, `internal/cli/{init,start,stop,restart,rebuild,exec,shell,delete,ls}.go`)**
   - Uses the **Docker Engine Go SDK** (`github.com/docker/docker` `v28.5.2+incompatible`) directly — no shelling out to the `docker` CLI.
   - Generates a lightweight `ubuntu:26.04` Dockerfile **in memory** with `ca-certificates` + `curl` preinstalled plus validated `packages:` from `.dotdev.yml`.
   - Each initialized directory gets its own container (`<cwd>:/workspace`), dedicated bridge network (`dotdev-net-<name>`), and consistent labels (`com.dotdev.managed=true`, `com.dotdev.name=<name>`, `com.dotdev.workdir=<root>`).
   - Dual state tracking:
     - Project-local gitignored `.dotdev.lock` containing only the plain `container_id` (created empty by `init`, populated by `start`, removed by `delete`).
     - Centralized `~/.config/dotdev/state.json` (`0700` dir, `0600` atomic write) enforcing unique container names across root paths so `--name`/`-n` works from any directory.

2. **OpenShell — Shared policy-locked agent sandbox (`internal/openshell`, `internal/cli/openshell.go`, `docker/openshell-agent.Dockerfile`)**
   - Keeps **zero extra VMs**: runs on top of Docker Desktop using **NVIDIA OpenShell**.
   - Single persistent sandbox (`dotdev-openshell`) built locally from `docker/openshell-agent.Dockerfile` (`dotdev/openshell-agent:latest`).
   - Runs **unprivileged (`agent`, UID/GID `1000`, no `sudo`)** at runtime with Landlock + `seccomp` + default-deny outbound allowlist (`policy.yaml`).
   - Credentials are **never** stored as raw values in `.env`, `.dotdev.yml`, `state.json`, `config.json`, `policy.yaml`, or CLI argv (`creds set` uses hidden prompt, `--from-env`, or `--stdin` only).

Before making architectural or cross-cutting changes, read [`DESIGN.md`](./DESIGN.md) (wiring diagram and key design decisions) and the relevant spec under [`specs/`](./specs/):
- [`specs/SPEC.md`](./specs/SPEC.md) — Phase 1 lifecycle, resolution rules, labeling, exit codes.
- [`specs/SPEC-V2.md`](./specs/SPEC-V2.md) — landscape comparison of isolation/reproducibility options.
- [`specs/SPEC-OPENSHELL.md`](./specs/SPEC-OPENSHELL.md) — shared OpenShell sandbox design.

## 2. Package Map

```text
cmd/dotdev/main.go             Entrypoint; exits with cli.Execute() code
docker/
  AGENT_CONTEXT.md             Canonical runtime context symlinked into agent CLIs inside the sandbox
  openshell-agent.Dockerfile   Local ubuntu:26.04 unprivileged agent image (uid/gid 1000)
internal/
  cli/                         Cobra commands (Phase 1 + openshell subcommand tree)
  config/                      .dotdev.yml loader/starter, literal .env parser, name/port/volume parsers
  docker/                      Docker SDK wrapper + shared labels/naming helpers
  dockerfile/                  In-memory ubuntu:26.04 Dockerfile generator + tar build context
  lockfile/                    .dotdev.lock read/write/remove + idempotent .gitignore updater
  openshell/                   ~/.config/dotdev/openshell/ config, creds helpers, openshell CLI wrapper
  state/                       ~/.config/dotdev/state.json atomic JSON registry
  version/                     ldflags build metadata
specs/                         Design specs (SPEC.md, SPEC-V2.md, SPEC-OPENSHELL.md)
DESIGN.md                      Architecture, Mermaid wiring diagram, key design decisions
Justfile                       Standard dev recipes
```

## 3. Development Commands (`Justfile`)

Always use these recipes (do not commit the compiled `./dotdev` binary — it is gitignored):

```bash
just setup                  # go mod download && go mod tidy
just fmt                    # gofmt -w .
just lint                   # go vet ./... (+ golangci-lint if installed)
just build                  # go build with version/commit ldflags -> ./dotdev
just install                # build + install -d ~/.local/bin + install -m 755 (override with INSTALL_DIR)
just openshell-build-image  # docker build -f docker/openshell-agent.Dockerfile -t dotdev/openshell-agent:latest .
just openshell-clean        # stop/uninstall OpenShell leftovers without touching Phase 1 containers
go test -v ./...            # run all unit tests
```

Note on Fish completions:
```fish
dotdev completion fish > ~/.config/fish/completions/dotdev.fish
```

## 4. Key Design Decisions & Conventions

- **Validate before destroying:** `dotdev rebuild` (and `runStart` with `rebuild: true`) validates `.dotdev.yml`, `.env`, ports, volumes, and the generated Dockerfile *before* calling `DeleteContainerAndResources`.
- **Safe deletion:** `DeleteContainerAndResources` / `CleanupManagedResources` remove only Docker resources labeled `com.dotdev.managed=true` and `com.dotdev.name=<name>` (plus anonymous volumes). **Never** delete host bind mounts or pre-existing external named volumes.
- **No `--rebuild` flag on `start`:** use the dedicated `dotdev rebuild` command. `dotdev restart` only calls `ContainerRestart` and does **not** reload `.dotdev.yml`/`.env`.
- **`list` is primary, `ls` is alias:** root usage template renders `list,ls` in `dotdev help`.
- **Exit codes:** `0` success, `1` runtime error, `2` flag/usage error (`SetFlagErrorFunc`), remote exit code propagated directly for `exec` and `shell`.
- **`exec` flag passthrough:** both `dotdev exec` and `dotdev openshell exec` call `cmd.Flags().SetInterspersed(false)` so flags like `ls -la` don't require `--`.
- **Atomic secret-safe writes:** `~/.config/dotdev/` and `~/.config/dotdev/openshell/` are created/chmodded `0700`; state/config/policy files are written atomically with `0600`.
- **No secret values on argv:** never add `--creds KEY=VALUE` flags; always pass secrets via hidden prompt, `--from-env`, or `--stdin`.
- **Loopback defaults:** port bindings default to `127.0.0.1` unless explicitly specified otherwise (e.g., `0.0.0.0:3000:3000`).

## 5. Dependency & Environment Gotchas (Read Before Changing!)

1. **Docker SDK version:** `go.mod` pins `github.com/docker/docker v28.5.2+incompatible` (required for `api/types/build`) and `github.com/pkg/errors v0.9.1` (older `v0.8.1` breaks `errors.Is`/`errors.As` inside Docker's client).
2. **macOS Apple Silicon + Rosetta 2:** shells may run under Rosetta 2 (`runtime.GOARCH == "amd64"` on M1/M2/M3/M4). Always detect real hardware with `sysctl -n hw.optional.arm64` and run Homebrew / OpenShell installers via `arch -arm64` when targeting `/opt/homebrew`.
3. **OpenShell Homebrew `0.1.13` gap:** `homebrew-core`'s `openshell 0.1.13` omits `openshell-driver-docker`. `internal/openshell/client.go` downloads the prebuilt **`v0.1.12`** `openshell-driver-docker-<triple>.tar.gz` into `~/.local/libexec/openshell/openshell-driver-docker` **before** running OpenShell's `install.sh`.
4. **OpenShell real CLI & schema (`0.1.13`):**
   - Reuse running gateway if `openshell status` succeeds (Homebrew runs `sh.brew.openshell` on `https://localhost:17670`).
   - Fallback native `openshell-gateway` requires `[openshell]\nversion = 2` in `gateway.toml` (`[openshell.gateway]`, `[openshell.driver.docker]`).
   - Sandbox commands: `openshell sandbox get <name>`, `sandbox create --name ... --from ... --policy ...`, `sandbox exec --name ... --workdir ... [--tty|--no-tty] -- <cmd...>`, `sandbox connect <name>`.
   - Policy YAML (`openshell policy lint <file>` validates offline): uses `filesystem_policy`, `landlock`, `process` (**numeric UID/GID strings `"1000"` or `"sandbox"`**, never `"agent"`), and `network_policies` — **no** `credentials:` field.
5. **Docker Desktop host networking:** On macOS, `openshell-driver-docker` uses `network_mode=Host` targeting `https://127.0.0.1:17670`. Docker Desktop must have **Settings → Resources → Network → Enable host networking** enabled so `openshell-supervisor` can reach the host gateway.
6. **Test offline:** Always run `go test ./...` and `just lint` + `just build` after changes. Unit tests exist for `internal/config`, `internal/dockerfile`, `internal/lockfile`, `internal/openshell`, and `internal/state`. When changing `GeneratePolicyYAML`, verify it with `openshell policy lint <tmpfile>` when `openshell` is installed.
7. **Git signing note:** local repo environment may lack `~/.ssh/id_ed25519.pub`; do not commit `.dotdev.lock`, `.env`, or `./dotdev`.

## 6. Checklist Before Finishing Any Change

1. Update code and matching unit tests.
2. Run `just fmt && just lint && just build && go test ./...`.
3. If `GeneratePolicyYAML` changed, validate offline with `openshell policy lint`.
4. If CLI UX, flags, or architecture changed, update `README.md`, `DESIGN.md`, and the relevant doc under `specs/`.
5. If `docker/openshell-agent.Dockerfile` tools, paths, or constraints changed, keep `docker/AGENT_CONTEXT.md` in sync (then rebuild with `just openshell-build-image && dotdev openshell rebuild`). Note: OpenShell sets `HOME=/workspace` at runtime, so agent CLI symlinks must exist under both `/home/agent` and `/workspace` (`.config/opencode`, `.gemini`, `.copilot`), and `/etc/dotdev` must remain `0755`. The release workflow publishes the slim base image (no third-party CLIs) to GHCR and injects `dotdev/internal/openshell.DefaultImageTag` via `-ldflags`; `CreateSandbox` runs the built-in post-create provisioning script to install `opencode` and `agy` into `/home/agent`.
6. Run `just install` if the user wants the updated binary in `~/.local/bin/dotdev`.
