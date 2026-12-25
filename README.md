# dotdev

A lightweight Go CLI wrapper around the Docker SDK for spinning up reproducible, directory-scoped Ubuntu `26.04` development machines on macOS.

> **Status:** Design / Specification phase (Draft v0.4). No Go implementation exists yet.
> See [SPEC.md](./SPEC.md) for the updated architecture, command contracts, and final review checklist.

## Goals

- Single native macOS binary (`dotdev`) using the official Docker SDK (no shelling out to the `docker` CLI for core lifecycle ops).
- One reproducible development machine per initialized directory, built on lightweight `ubuntu:26.04` with `curl` preinstalled — mount `cwd` to `/workspace` and do whatever you need inside.
- Dual state tracking: a gitignored `.dotdev.lock` (plain `container_id`) in each project root, plus a centralized `~/.config/dotdev/state.json` registry enforcing unique container names and storing root paths so any command works from anywhere with `--name`/`-n`.
- Declarative overrides (ports, extra volumes, env, shell, extra `apt` packages like `git`) via `.dotdev.yml`, plus automatic `.env` loading and network isolation.
- Clean teardown: `dotdev delete` (via `.dotdev.lock` or `--name`) removes the container along with all linked Docker-managed resources (anonymous volumes, managed named volumes, managed network, managed image, lockfile, and state entry).

## Planned Commands

| Command | Summary |
|---|---|
| `dotdev version` | Print `dotdev` version, commit, and Go/platform info. |
| `dotdev help` | Show usage and command help. |
| `dotdev init` | Verify Docker daemon is running, register unique name & root path in `~/.config/dotdev/state.json`, and scaffold `.dotdev.lock`, `.env`, `.dotdev.yml`, and `.gitignore` entries. |
| `dotdev start` | Generate Dockerfile from `.dotdev.yml`, build lightweight `ubuntu:26.04` image, create/start container with root path mounted to `/workspace`, update `.dotdev.lock` and `~/.config/dotdev/state.json`. |
| `dotdev stop` | Stop the resolved container and update state. |
| `dotdev restart` | Restart the resolved container and update state. |
| `dotdev rebuild` | Reload `.dotdev.yml`/`.env`, rebuild image, and recreate the container (running or stopped). |
| `dotdev exec` | Execute a command inside the resolved container (default workdir `/workspace`). |
| `dotdev shell` | Attach an interactive TTY shell inside the resolved container, landing in `/workspace`. |
| `dotdev delete` | Stop (with `--force`) and remove the resolved container and all linked Docker-managed resources, plus `.dotdev.lock` and its `~/.config/dotdev/state.json` entry. |
| `dotdev ls` (`list`) | Display all tracked containers in a table with live status, ID, image, ports, and root path. |

## Development (`Justfile`)

| Recipe | Summary |
|---|---|
| `just setup` | Download and tidy Go dependencies. |
| `just build` | Build the `dotdev` binary. |
| `just lint` | Run linters / `go vet`. |
| `just fmt` | Format Go source files. |
| `just install` | Build and install `dotdev` locally on macOS. |

## Target Platform

- macOS (Apple Silicon `arm64` and Intel `amd64`), distributed as a single Go binary.
- Requires a running Docker daemon (e.g., [Docker Desktop for Mac](https://docs.docker.com/desktop/setup/install/mac-install/) or another Docker-compatible daemon exposing a Docker socket).

## Next Steps

1. Review and critique [SPEC.md](./SPEC.md) (Draft v0.2).
2. Finalize the remaining open questions in Section 11.
3. Implement the Go CLI in this repository.
