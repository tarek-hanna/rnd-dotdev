# AGENTS.md — `dotdev` Developer & Agent Guide

Architecture, conventions, commands, and macOS/OpenShell gotchas for maintaining `dotdev`. Read [docs/explanation/architecture.md](./docs/explanation/architecture.md) for the full design and wiring diagram.

## 1. Package Map

```text
cmd/dotdev/main.go             Entrypoint; exits with cli.Execute() code
docker/
  AGENT_CONTEXT.md             Canonical runtime context symlinked into agent CLIs in the sandbox
  openshell-agent.Dockerfile   Slim ubuntu:26.04 base image (uid/gid 1000, OSS tools only)
internal/
  agent/                       ACP JSON-RPC 2.0 engine, per-agent drivers, host-side journals, and idempotent metrics store
  cli/                         Unified Cobra commands (root, workspace, web, creds, gh, config, openshell_remote, update, version)
  config/                      .dotdev.yml v2 loader and starter template
  dockerfile/                  In-memory layered Dockerfile generator + package validation
  lockfile/                    .dotdev.lock read/write/remove + idempotent .gitignore updater
  openshell/                   Global/workspace config & policy generator, provider creds, CLI wrapper, doctor, remote
  state/                       ~/.config/dotdev/state.json atomic JSON registry
  version/                     ldflags build metadata
  web/                         Mission Control HTTP API, stateless HMAC auth, QR pairing, embedded SPA (`dist/`)
web/                           React 19 + Vite + TypeScript + Tailwind v4 + Biome + Vitest frontend (managed with Bun)
.github/
  pull_request_template.md     PR checklist template
  rulesets.json                Branch protection rules for main
  workflows/                   check.yml, coverage.yml, docs.yml, pr.yml, release.yml, ruleset.yml, security.yml, sign.yml
.octocov.yml                   octocov PR coverage diff and baseline tracking config
.testcoverage.yml              go-test-coverage threshold config
docs/                          Diátaxis documentation (tutorials, how-to, reference, explanation)
CONTRIBUTING.md                Contributor setup and PR guide
SECURITY.md                    Private vulnerability reporting policy
CHANGELOG.md                   Release history (Keep a Changelog)
Justfile                       Standard dev recipes
```

## 2. Development Commands (`Justfile`)

Never commit the compiled `./dotdev` binary (gitignored).

```bash
just setup                  # install Go and web/ dependencies (setup-go + setup-js)
just setup-go               # go mod download && go mod tidy
just setup-js               # install frontend dependencies in web/ via Bun
just fmt                    # format Go and frontend source files (fmt-go + fmt-js)
just fmt-go                 # gofmt -w .
just fmt-js                 # cd web && bun run fmt
just lint                   # run Go and frontend static checks (lint-go + lint-js)
just lint-go                # go vet ./... (+ golangci-lint if installed)
just lint-js                # cd web && bun run lint && bun run typecheck
just docs-lint              # markdownlint-cli2 (if installed)
just test                   # run Go and frontend unit tests (test-go + test-js)
just test-go                # go test ./...
just test-js                # cd web && bun run test
just cover                  # run Go and frontend coverage (cover-go + cover-js)
just cover-go               # go test -race -coverprofile=coverage.out ./... && summary
just cover-js               # cd web && bun run test:coverage
just cover-html             # generate coverage.html from Go coverage.out
just cover-check            # enforce Go thresholds via go-test-coverage (.testcoverage.yml)
just semgrep                # Semgrep SAST scan
just trivy                  # Trivy vuln, misconfig, and secret scan
just security               # run semgrep + trivy
just build                  # build web/ bundle and embed into ./dotdev (build-js + build-go)
just build-js               # cd web && bun run build -> internal/web/dist
just build-go               # go build with version/commit ldflags -> ./dotdev
just dev-web                # start Vite HMR dev server on 0.0.0.0:5173
just install                # build + install to ~/.local/bin/dotdev (override with INSTALL_DIR)
just openshell-build-image  # docker build -f docker/openshell-agent.Dockerfile -t dotdev/openshell-agent:latest .
just openshell-clean        # stop/uninstall OpenShell leftovers
```

## 3. Core Conventions

- **Validate before destroying:** `dotdev rebuild` validates `.dotdev.yml`, packages, and image *before* deleting the sandbox.
- **Safe deletion:** `dotdev delete` preserves `projects` and `config` Docker volumes unless `--volumes` is passed.
- **Exit codes:** `0` success, `1` runtime error, `2` flag/usage error, or the remote exit code for `exec`/`shell`.
- **`exec` flag passthrough:** `dotdev exec` uses `SetInterspersed(false)`.
- **Atomic secret-safe writes:** `~/.config/dotdev/` and `~/.config/dotdev/openshell/` are `0700`; state/config/policy files are written atomically with `0600`.
- **No secret values on argv:** pass credentials via hidden prompt, `--from-env`, or `--stdin`.
- **Base image vs runtime CLI provisioning:** keep third-party agent CLIs (`opencode`, `agy`, `copilot`) out of `docker/openshell-agent.Dockerfile`; keep `provisionAgentCLIsScript` internal in `internal/openshell/client.go`.

## 4. Hard-Won Gotchas

1. **Minimal `go.mod`:** only `cobra`, `golang.org/x/term`, `gopkg.in/yaml.v3`, and `rsc.io/qr` (pure-Go QR code generation for `dotdev web`). Docker operations use the `docker` CLI (no Docker SDK).
2. **Apple Silicon + Rosetta 2:** detect real hardware with `sysctl -n hw.optional.arm64`; run Homebrew/OpenShell installers via `arch -arm64` when targeting `/opt/homebrew`.
3. **OpenShell Homebrew `0.1.13`:** omits `openshell-driver-docker`. `internal/openshell/client.go` downloads prebuilt `v0.1.12` into `~/.local/libexec/openshell/openshell-driver-docker`.
4. **OpenShell host networking:** Docker Desktop must have **Settings → Resources → Network → Enable host networking** enabled so `openshell-supervisor` reaches `https://127.0.0.1:17670`.
5. **Gateway config:** `[openshell.drivers.docker]` (plural) with `allow_driver_config = true` in `/opt/homebrew/var/openshell/gateway.toml`. Run `dotdev doctor` after `brew upgrade openshell`.
6. **Policy schema:** `policy.yaml` uses numeric `run_as_user`/`run_as_group: "1000"` and `read_write: [/workspace, /tmp, /dev/null, /dev/ptmx, /dev/pts, /home/agent]` (never symlinked subdirs like `/home/agent/.gemini`). Validate offline with `openshell policy lint <file>`.
7. **OpenShell L7 proxy `%2f` bug:** OpenShell's L7 HTTP proxy rejects URL-encoded `%2f` paths (e.g., scoped npm packages). `GeneratePolicyYAML` emits L4 pass-through (`port: 443`, `tls: skip`, omitting `protocol`/`enforcement`/`access`) for `registry.npmjs.org` while still enforcing host+port+binary, and `ProvisionAgentCLIs` pipes `opencode.ai/v2/install` through `sed 's/%2f/\//g'` before `bash`.
8. **Installer download hosts:** `opencode` fetches from `registry.npmjs.org`; `agy` queries `antigravity-cli-auto-updater-974169037036.us-central1.run.app` and downloads tarballs from `storage.googleapis.com`.
9. **`config set allow_hosts` replaces custom hosts:** passing a value replaces custom hosts (no `+host` append syntax), while `LoadConfigFrom` always merges built-in `defaultAllowHosts` on load so upgrades never break built-in agent CLIs (`opencode`, `agy`, `copilot`) or GitHub access.
10. **Persistent OpenShell volumes:** `/workspace/projects` (`dotdev-<name>-projects`) and `/workspace/config` (`dotdev-<name>-config`) are labeled with `openshell.ai/sandbox-attachable=true`, `openshell.ai/sandbox-attachable-workspace=default`, `com.dotdev.managed=true`, and `com.dotdev.workspace=<name>`. Both mountpoints must be pre-created owned by `agent:agent` (`1000:1000`) in `docker/openshell-agent.Dockerfile`.
11. **Signature verification on PRs only:** `.github/workflows/sign.yml` runs on `pull_request` (and `workflow_dispatch`), not `push` to `main`. Required check contexts in `.github/rulesets.json` are `"check / lint, test, and build"` and `"Verify commit signatures"`.
12. **Do not commit:** `.dotdev.lock`, `.env`, `./dotdev`, `coverage.out`, `coverage.html`, `web/node_modules`, `web/coverage`, or `internal/web/dist/assets`.

## 5. Checklist Before Finishing Any Change

1. Update code and matching unit tests.
2. Run `just fmt && just lint && just build && just test` (and `just security` when Semgrep/Trivy are installed).
3. If `GeneratePolicyYAML` changed, validate offline with `openshell policy lint`.
4. If CLI UX, flags, or architecture changed, update `README.md`, `CHANGELOG.md`, `AGENTS.md`, and the matching Diátaxis page under `docs/` (`tutorials/`, `how-to/`, `reference/`, `explanation/`), then run `just docs-lint`.
5. If `docker/openshell-agent.Dockerfile` tools, paths, or constraints changed, keep `docker/AGENT_CONTEXT.md` in sync.
6. Run `just install` if the updated binary should be installed to `~/.local/bin/dotdev`.

## 6. Pull Request Workflow

1. Fetch and rebase onto the latest `origin/main` before opening or updating a PR (`git fetch origin main && git rebase origin/main`) and resolve any conflicts.
2. Run `just fmt && just lint && just build && just test` (and `just security` when available) before committing.
3. Commit with SSH signing enabled so GitHub verifies every commit (required check: `Verify commit signatures`).
4. Push the branch and open the PR using `.github/pull_request_template.md`, filling every section (`Done`, `QA`, `Ticket`, `Documentation`, `Screenshots`). Use `N/A` when a section does not apply rather than deleting or replacing the template.
