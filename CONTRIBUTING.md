# Contributing to dotdev

Thank you for contributing to `dotdev`. Read [AGENTS.md](./AGENTS.md) for architecture details, package layout, and OpenShell gotchas on macOS.

## Prerequisites

- macOS (Apple Silicon `arm64` or Intel `amd64`)
- Go `1.26+`
- [`just`](https://github.com/casey/just)
- Docker Desktop for Mac (for sandbox and image testing)
- Optional: `golangci-lint`, `go-test-coverage`, `semgrep`, `trivy`, and `markdownlint-cli2`

## Local Setup

Clone the repository and download Go dependencies:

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
just fmt          # format Go files
just lint         # run go vet (and golangci-lint if installed)
just build        # compile ./dotdev with version metadata
just test         # run Go unit tests
just cover        # run tests with race detector and coverage summary
just cover-check  # check coverage thresholds via go-test-coverage
just security     # run Semgrep SAST and Trivy scans (when installed)
```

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
