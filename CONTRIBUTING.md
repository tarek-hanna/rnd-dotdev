# Contributing to dotdev

Thank you for contributing to `dotdev`. Read [AGENTS.md](./AGENTS.md) for architecture details, package layout, and OpenShell notes for macOS and Linux.

## Prerequisites

- macOS (Apple Silicon `arm64` or Intel `amd64`) or Linux (Ubuntu/Debian `amd64` or `arm64`)
- [`just`](https://github.com/casey/just) (plus `curl`, `tar`, and `unzip` if letting `just setup` bootstrap toolchains)
- Go `1.26+` (auto-installed into `~/.local/go` by `just setup` if missing)
- [Bun](https://bun.sh) (auto-installed into `~/.bun` on hosts or `/workspace/config/bun` inside sandboxes by `just setup` if missing)
- Docker Desktop (macOS) or Docker Engine (Linux) for sandbox and image testing
- Optional: `golangci-lint`, `go-test-coverage`, `semgrep`, `trivy`, and `markdownlint-cli2`

## Local Setup

Clone the repository and bootstrap Go and frontend (`web/`) toolchains and dependencies:

```bash
git clone https://github.com/tarek-hanna/rnd-dotdev.git
cd rnd-dotdev
just setup
```

Build and install the local binary into `~/.local/bin/dotdev`:

```bash
just install
```

## Run Checks

Run these checks before committing:

```bash
just fmt          # format Go and web/ files (fmt-go + fmt-js)
just lint         # run Go vet/lint and web/ lint + typecheck (lint-go + lint-js)
just build        # build web/ assets and compile ./dotdev (build-js + build-go)
just test         # run Go and web/ unit tests (test-go + test-js)
just cover        # run Go and web/ coverage reports (cover-go + cover-js)
just cover-check  # check Go coverage thresholds via go-test-coverage
just dev-web      # start Vite HMR dev server on 0.0.0.0:5173
just security     # run Semgrep SAST and Trivy scans (when installed)
```

Language-specific targets (`setup-go`, `setup-js`, `fmt-go`, `fmt-js`, `lint-go`, `lint-js`, `test-go`, `test-js`, `cover-go`, `cover-js`, `build-go`, `build-js`) can also be run individually.

If you edit Markdown files, run `just docs-lint` when `markdownlint-cli2` is installed.

## Pull Request Workflow

1. Create a branch from the latest `origin/main`.
2. Rebase onto `origin/main` before opening or updating your PR (`git fetch origin main && git rebase origin/main`).
3. Commit with SSH signing enabled. All commits must pass the `Verify commit signatures` check.
4. Keep documentation in sync with code changes in the same PR:
   - Update `README.md` or the relevant page under `docs/` when behavior, commands, or flags change.
   - Update `CHANGELOG.md` under `[Unreleased]` for notable changes.
   - Update `docker/AGENT_CONTEXT.md` if sandbox base image tools or constraints change.
5. Fill out every section of `.github/pull_request_template.md` (`Done`, `QA`, `Ticket`, `Documentation`, `Screenshots`). Use `N/A` instead of deleting sections.

## Security

Do not report security vulnerabilities in public issues. Follow [SECURITY.md](./SECURITY.md).

## License

By contributing, you agree that your contributions will be licensed under the [MIT License](./LICENSE).
