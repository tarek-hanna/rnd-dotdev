# AGENTS.md — `dotdev` Developer & Agent Guide

Architecture, conventions, build/test commands, and macOS/OpenShell gotchas for maintaining `dotdev`. Read [DESIGN.md](./DESIGN.md) for the full specification and wiring diagram.

## 1. Package Map

```text
cmd/dotdev/main.go             Entrypoint; exits with cli.Execute() code
docker/
  AGENT_CONTEXT.md             Canonical runtime context symlinked into agent CLIs in the sandbox
  openshell-agent.Dockerfile   Slim ubuntu:26.04 base image (uid/gid 1000, OSS tools only)
internal/
  cli/                         Cobra commands: Phase 1, openshell, openshell_remote, update, version
  config/                      .dotdev.yml loader, literal .env parser, name/port/volume parsers
  docker/                      Docker SDK wrapper + labels/naming helpers
  dockerfile/                  In-memory ubuntu:26.04 Dockerfile generator + tar build context
  lockfile/                    .dotdev.lock read/write/remove + idempotent .gitignore updater
  openshell/                   Config/policy generator, provider creds, CLI wrapper, remote access
  state/                       ~/.config/dotdev/state.json atomic JSON registry
  version/                     ldflags build metadata
.github/
  rulesets.json                Branch protection rules for main
  workflows/                   check.yml, pr.yml, release.yml, ruleset.yml, sign.yml
DESIGN.md                      Architecture, Mermaid wiring diagram, and full specification
Justfile                       Standard dev recipes
```

## 2. Development Commands (`Justfile`)

Never commit the compiled `./dotdev` binary (gitignored).

```bash
just setup                  # go mod download && go mod tidy
just fmt                    # gofmt -w .
just lint                   # go vet ./... (+ golangci-lint if installed)
just build                  # go build with version/commit ldflags -> ./dotdev
just install                # build + install to ~/.local/bin/dotdev (override with INSTALL_DIR)
just openshell-build-image  # docker build -f docker/openshell-agent.Dockerfile -t dotdev/openshell-agent:latest .
just openshell-clean        # stop/uninstall OpenShell leftovers (leaves Phase 1 containers untouched)
go test ./...               # run all unit tests
```

## 3. Core Conventions

- **Validate before destroying:** `dotdev rebuild` validates `.dotdev.yml`, `.env`, ports, volumes, and the generated Dockerfile *before* deleting managed resources.
- **Safe deletion:** only remove Docker resources labeled `com.dotdev.managed=true` and `com.dotdev.name=<name>` (plus anonymous volumes). Never delete host bind mounts or external named volumes.
- **No `--rebuild` on `start`:** use `dotdev rebuild`. `dotdev restart` only calls `ContainerRestart`.
- **Exit codes:** `0` success, `1` runtime error, `2` flag/usage error, or the remote exit code for `exec`/`shell`.
- **`exec` flag passthrough:** `dotdev exec` and `dotdev openshell exec` use `SetInterspersed(false)`.
- **Atomic secret-safe writes:** `~/.config/dotdev/` and `~/.config/dotdev/openshell/` are `0700`; state/config/policy files are written atomically with `0600`.
- **No secret values on argv:** always pass credentials via hidden prompt, `--from-env`, or `--stdin`.
- **Loopback defaults:** port bindings default to `127.0.0.1` unless explicitly specified.
- **Base image vs runtime CLI provisioning:** never bake third-party agent CLIs (`opencode`, `agy`, `copilot`) into `docker/openshell-agent.Dockerfile`. Keep the built-in post-create script internal in `internal/openshell/client.go` (not user-editable).

## 4. Hard-Won Gotchas

1. **Docker SDK pinning:** `go.mod` pins `github.com/docker/docker v28.5.2+incompatible` and `github.com/pkg/errors v0.9.1`.
2. **Apple Silicon + Rosetta 2:** detect real hardware with `sysctl -n hw.optional.arm64`; run Homebrew/OpenShell installers via `arch -arm64` when targeting `/opt/homebrew`.
3. **OpenShell Homebrew `0.1.13`:** omits `openshell-driver-docker`. `internal/openshell/client.go` downloads prebuilt `v0.1.12` into `~/.local/libexec/openshell/openshell-driver-docker` before running `install.sh`.
4. **OpenShell host networking:** Docker Desktop must have **Settings → Resources → Network → Enable host networking** enabled so `openshell-supervisor` reaches `https://127.0.0.1:17670`.
5. **Policy schema:** `policy.yaml` uses numeric `run_as_user`/`run_as_group: "1000"` (no `credentials:` field). Validate offline with `openshell policy lint <file>` when changing `GeneratePolicyYAML`.
6. **Landlock & `HOME=/workspace`:** OpenShell overrides `HOME=/workspace` at runtime, so `AGENT_CONTEXT.md` symlinks must exist under both `/home/agent` and `/workspace` (`.config/opencode`, `.gemini`, `.copilot`), with `/etc/dotdev` mode `0755`. `/home/agent` must remain in `read_write` (and `/home/agent/.opencode/bin` pre-created) so post-create `mkdir` succeeds under Landlock.
7. **OpenShell L7 proxy `%2f` bug:** OpenShell's REST proxy drops TLS connections with percent-encoded `%2f` in URL paths. `ProvisionAgentCLIs` pipes `opencode.ai/v2/install` through `sed 's/%2f/\//g'` before `bash`.
8. **Installer download hosts:** `opencode` fetches from `registry.npmjs.org`; `agy` queries `antigravity-cli-auto-updater-974169037036.us-central1.run.app` and downloads tarballs from `storage.googleapis.com`. All three are in `defaultAllowHosts`.
9. **`config set allow_hosts` replaces:** passing a value to `dotdev openshell config set allow_hosts` replaces the entire list (no `+host` append syntax).
10. **Remote images auto-pull:** `checkAgentImage` automatically runs `docker pull` for remote registry images (`IsRemoteImage`) when missing locally; `just openshell-build-image` is only suggested for local-only tags.
11. **Signature verification on PRs only:** `.github/workflows/sign.yml` runs on `pull_request` (and `workflow_dispatch`), not `push` to `main`, because GitHub's **Rebase and merge** strips local SSH signatures. Required check contexts in `.github/rulesets.json` are `"ci / Lint, test, and build"` and `"Verify commit signatures"`.
12. **Persistent OpenShell volumes:** `/workspace/projects` (`dotdev-openshell-projects`) and `/workspace/config` (`dotdev-openshell-config`) are mounted via `--driver-config-json` (`allow_driver_config = true` required under `[openshell.drivers.docker]` in gateway config). Both mountpoints must be pre-created owned by `agent:agent` (`1000:1000`) in `docker/openshell-agent.Dockerfile`. `ProvisionAgentCLIs` links CLI session/config dirs into `/workspace/config` and refreshes `AGENTS.md` symlinks.
13. **Do not commit:** `.dotdev.lock`, `.env`, or `./dotdev`.

## 5. Checklist Before Finishing Any Change

1. Update code and matching unit tests.
2. Run `just fmt && just lint && just build && go test ./...`.
3. If `GeneratePolicyYAML` changed, validate offline with `openshell policy lint`.
4. If CLI UX, flags, or architecture changed, update `README.md`, `DESIGN.md`, and `AGENTS.md`.
5. If `docker/openshell-agent.Dockerfile` tools, paths, or constraints changed, keep `docker/AGENT_CONTEXT.md` in sync (then run `just openshell-build-image && dotdev openshell rebuild`).
6. Run `just install` if the updated binary should be installed to `~/.local/bin/dotdev`.

## 6. Pull Request Workflow

1. Fetch and rebase onto the latest `origin/main` before opening or updating a PR (`git fetch origin main && git rebase origin/main`) and resolve any conflicts.
2. Run `just fmt && just lint && just build && go test ./...` before committing.
3. Commit with SSH signing enabled so GitHub verifies every commit (required check: `Verify commit signatures`).
4. Push the branch and open the PR using `.github/pull_request_template.md`, filling every section (`Done`, `QA`, `Ticket`, `Documentation`, `Screenshots`). Use `N/A` when a section does not apply rather than deleting or replacing the template.
