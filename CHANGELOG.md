# Changelog

All notable changes to `dotdev` are documented in this file.

The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and releases use [Semantic Versioning](https://semver.org/).

## [Unreleased]

### Added

- First-class Linux (Ubuntu/Debian, `amd64` & `arm64`) host support alongside macOS: `systemd` user-service gateway management (`openshell-gateway`), OS-aware `dotdev doctor` diagnostics (Docker Engine + socket permissions and Linux `gateway.toml` / `gateway.d/*.toml` inspection), `xdg-open` desktop browser support, Linux VS Code/Zed editor paths, `linux/arm64` release binaries, and zero-sudo Go/Bun auto-bootstrapping in `just setup` / `just install`.
- Agent session UI improvements in `dotdev web` (`web/` + `internal/agent/`): XSS-safe GFM Markdown rendering (`react-markdown` + `remark-gfm`) with copyable fenced code blocks for live and resumed assistant/thinking output, desktop `Enter`-to-send / `Shift+Enter`-for-newline composer keybinds (preserving `Enter` newline on touch keyboards), composer Model / Thinking Level / Mode selectors (below the prompt box, removing the duplicate sidebar panel) with unknown-model recovery and live **Skip permissions** (`dangerously-skip-permissions`) mode toggle, per-session `configOptions` persistence, `models.availableModels` / `modes.availableModes` synthesis, `SetConfigOption` auto-reattach with `session/set_model`/`session/set_mode` fallback, and optional `model` on session launch.
- ACP-native Agent Control Plane inside `dotdev web` (`internal/agent/` + `web/`): unified live JSON-RPC 2.0 interaction over `openshell sandbox exec --no-tty` for `opencode`, `agy`, and `copilot`, per-workspace tagged active and historical sessions, native CLI session discovery (`session/list`) with 1-click **Resume in UI**, 1-tap permission approvals and Copilot elicitation forms, live Git diffs, and idempotent token/context/cost/tool usage metrics persisted on the host (`agent-sessions.json`, `agent-journals/`, `agent-metrics.json`).
- `dotdev web` Mission Control web dashboard (`--port`, `--remote`, `--https-port`, `--read-only`, `--no-open`) embedded directly into the Go binary (`internal/web/` + `web/`), featuring persistent multi-device HMAC cookie sessions (`~/.config/dotdev/openshell/sessions.json` with `0600` atomic writes, per-device listing, server-side logout, and single-device revocation with targeted SSE stream cancellation), terminal/SVG QR and short-code pairing (`rsc.io/qr`), CSRF/Origin protection, live SSE log streaming, fleet/workspace lifecycle and port management, Git identity and global settings editors, mobile-friendly navigation, and Dark/Light/System themes.
- Composed Go and Bun/JS `Justfile` recipes (`setup`, `fmt`, `lint`, `test`, `cover`, `build`, `dev-web`) and Bun CI/release/Dependabot integration.
- `dotdev expose` command (`<port...>`, `list`, `stop [--all]`) and declarative `network.ports` in `.dotdev.yml` for loopback-only (`127.0.0.1`) port forwarding, started on `dotdev start`/`rebuild` (fails if binding fails), stopped on `stop`/`delete`, and displayed in `dotdev list` and `dotdev status`.
- `dotdev logs` wrapper over `openshell logs` (`-w`, `--lines`, `--tail`, `--since`, `--source`, `--level`).
- Secret redaction in `setCredentialScoped` error output so echoed provider values are never printed.
- `dotdev config add-host <host>` and `dotdev config remove-host <host>` to manage global `allow_hosts` incrementally (with live policy lint and push across running workspaces).
- `dotdev stop --all` to stop all running tracked workspaces.
- Dynamic shell completion for `-w`/`--workspace` names across all commands via Cobra's `completion` command.
- `dotdev editor vscode` and `dotdev editor zed` commands to open `/workspace/projects` (or `--path <dir>`) over OpenShell SSH with host-side server download and managed `~/.config/dotdev/openshell/ssh_config`.
- `dotdev config show --ssh [-w <ws>]` to print the editor-agnostic OpenShell SSH config block.
- Code coverage tracking with `go-test-coverage` (`.testcoverage.yml`) and `octocov` (`.octocov.yml`), `just cover`/`cover-html`/`cover-check` recipes, PR coverage diff comments in `check.yml`/`pr.yml`, and baseline tracking in `coverage.yml`.
- Diátaxis documentation structure under `docs/`, plus `CONTRIBUTING.md`, `SECURITY.md`, and `CHANGELOG.md`.

### Changed

- Standardized workspace selector flags to `-w` / `--workspace` across CLI commands and documentation.
- Added SHA-256 verification when downloading `openshell-driver-docker`.
- Added `-w` / `--workspace` filtering to `dotdev creds list`.
- Pushed updated `policy.yaml` live to all running workspaces instead of only the current directory's workspace.
- Generated local SSH `allowed_signers` for commit signature verification.
- Aligned docs, starter `.dotdev.yml`, `docker/openshell-agent.Dockerfile`, and `docker/AGENT_CONTEXT.md` (`copilot`, `antigravity`, `mergeDefaultAllowHosts`, `registry.npmjs.org`, `gateway.toml` paths, and legacy config keys).
- Moved architecture documentation from `DESIGN.md` to `docs/explanation/architecture.md`.

### Removed

- Completed `docs/specs/web-mission-control.md` implementation spec.

## [0.2.2] - 2026-12-30

### Added

- Out-of-the-box GitHub Copilot CLI provisioning and default network policies (`raw.githubusercontent.com`, `release-assets.githubusercontent.com`, `/home/agent/.local/bin/copilot`).

### Fixed

- `LoadConfigFrom` automatically merges missing `defaultAllowHosts` into existing `config.json` files while preserving custom hosts.

### Changed

- Replaced the inline command list in `README.md` with a structured table.

## [0.2.1] - 2026-12-30

### Added

- `dotdev gh` command for global and per-workspace GitHub identity and SSH commit signing (`config`, `sign create|import|show|remove`).
- Blocking Semgrep SAST and Trivy FS/secret/misconfiguration scans in CI (`just semgrep`, `just trivy`, `just security`).
- Dependabot cooldown configuration and pinned GitHub Actions SHAs.

### Fixed

- Auto-select the next free Tailscale HTTPS port starting at `8443` for concurrent remote sessions.
- Persist `agy` login state under `/workspace/config/antigravity`.
- Allow `/dev/ptmx` and `/dev/pts` in Landlock `read_write` for agent PTYs.
- Re-link persisted `/workspace/config/gitconfig` during provisioning.

### Changed

- Removed `rm` aliases in favor of `remove`.
- Renamed `--alias` to `--key` in `dotdev gh`.
- Renamed required CI check context to `check / lint, test, and build`.

## [0.2.0] - 2026-12-29

### Added

- Unified `dotdev` v2 CLI consolidating OpenShell workspace management at the top level (removed v1 direct-Docker mode and `dotdev openshell` prefix).
- Synced `.dotdev.yml` starter configuration.

### Changed

- Removed `down` alias in favor of `delete`.
- Addressed workspace, credential, remote, and `doctor` review feedback.

## [0.1.5] - 2026-12-29

### Added

- MIT `LICENSE`.
- Persistent per-workspace named Docker volumes (`dotdev-<name>-projects`, `dotdev-<name>-config`).
- `just test` recipe used across docs and CI.
- Pull request workflow documentation in `AGENTS.md`.

## [0.1.4] - 2026-12-29

### Fixed

- Rewrite `%2f` to `/` for OpenShell's L7 proxy during `opencode` installation.
- Allowlist `storage.googleapis.com` for `agy` downloads.

## [0.1.3] - 2026-12-28

### Fixed

- Landlock directory creation permissions and allowlist for post-create CLI provisioning.

## [0.1.2] - 2026-12-28

### Fixed

- Automatically pull remote OpenShell agent images when missing locally.

## [0.1.1] - 2026-12-28

### Changed

- Run commit signature verification workflow on pull requests only.

## [0.1.0] - 2026-12-28

### Added

- Initial tagged release with `install.sh`, CI/PR/release workflows, and OpenShell workspace management.
