# CLI Reference

Most workspace commands accept `-w` / `--workspace <workspace>` to target a workspace from any directory.

## Workspace Lifecycle

| Command | Description | Key Flags |
|---|---|---|
| `dotdev init` | Scaffold `.dotdev.yml`, `.dotdev.lock`, and update `.gitignore` | |
| `dotdev start` | Create and start the workspace sandbox and persistent volumes | `-w, --workspace <ws>` |
| `dotdev stop` | Stop the sandbox (preserves state and volumes) | `-w, --workspace <ws>`, `--all` |
| `dotdev restart` | Restart the sandbox (does not reload `.dotdev.yml`) | `-w, --workspace <ws>` |
| `dotdev rebuild` | Validate `.dotdev.yml`, then recreate the sandbox (volumes and creds preserved) | `-w, --workspace <ws>` |
| `dotdev status` | Show gateway, sandbox, volume, and credential status | `-w, --workspace <ws>` |
| `dotdev logs` | View OpenShell gateway and sandbox logs | `-w, --workspace <ws>`, `--lines <N>`, `--tail`, `--since <dur>`, `--source <gateway\|sandbox\|all>`, `--level <level>` |
| `dotdev list` (`ls`) | List all tracked workspaces (including exposed ports) | |
| `dotdev delete` | Remove the sandbox and managed SSH block (preserves volumes by default) | `-w, --workspace <ws>`, `--volumes`, `--force` |

## Execution & Agents

| Command | Description | Key Flags |
|---|---|---|
| `dotdev exec <cmd...>` | Run a command inside `/workspace` (`SetInterspersed(false)`) | `-w, --workspace <ws>` |
| `dotdev shell` | Open an interactive shell in `/workspace/projects/<workspace>` (falls back to `/workspace/projects` or `/workspace`) | `-w, --workspace <ws>` |
| `dotdev agent opencode` | Launch OpenCode CLI | `-w, --workspace <ws>`, `--remote` |
| `dotdev agent agy` | Launch Antigravity CLI (`agy`) | `-w, --workspace <ws>` |
| `dotdev agent copilot` | Launch GitHub Copilot CLI | `-w, --workspace <ws>` |
| `dotdev remote stop opencode` | Tear down Tailscale serve rule and port forward | `-w, --workspace <ws>` |
| `dotdev expose <port...>` | Forward sandbox port(s) to `127.0.0.1` on the host (prints help if no args) | `-w, --workspace <ws>` |
| `dotdev expose list` (`ls`) | List active exposed loopback port forwards for a workspace | `-w, --workspace <ws>` |
| `dotdev expose stop [port...]` | Stop one or more (or `--all`) exposed port forwards | `-w, --workspace <ws>`, `--all` |

## Mission Control Web Dashboard

| Command | Description | Key Flags |
|---|---|---|
| `dotdev web` | Start the foreground Mission Control web dashboard on `127.0.0.1` with terminal QR/short-code pairing, live ACP agent sessions (`opencode`, `agy`, `copilot`), 1-tap approvals and elicitation forms, per-workspace tagged session history, live Git diffs, and usage metrics | `--port <port>` (default `7777`, auto-probes up to `7799`), `--remote` (expose privately via `tailscale serve` HTTPS), `--https-port <port>`, `--read-only` (reject mutating API calls with HTTP 403), `--no-open` (do not auto-open browser) |

## Host Editors

| Command | Description | Key Flags |
|---|---|---|
| `dotdev editor vscode` | Connect VS Code Remote-SSH over `openshell ssh-proxy` | `-w, --workspace <ws>`, `--path <abs-dir>` (default `/workspace/projects`) |
| `dotdev editor zed` | Connect Zed Remote Development over SSH | `-w, --workspace <ws>`, `--path <abs-dir>` (default `/workspace/projects`) |

## Credentials

Raw secret values are never accepted on CLI arguments. Use the hidden prompt, `--from-env`, or `--stdin`.

| Command | Description | Key Flags |
|---|---|---|
| `dotdev creds set <KEY>` | Register a credential (global by default) | `--global`, `--workspace <ws>`, `--allow-host <host>`, `--from-env <VAR>`, `--stdin` |
| `dotdev creds list` | List tracked credentials (names and allowed hosts only) | `-w, --workspace <ws>` |
| `dotdev creds remove <KEY>` | Remove a credential | `--workspace <ws>`, `--force` |

## GitHub Identity & Commit Signing

Global by default under `~/.config/dotdev/openshell/gh/`. Pass `-w <ws>` to override per workspace.

| Command | Description | Key Flags |
|---|---|---|
| `dotdev gh config show` | Show configured Git username and email | `--global`, `-w, --workspace <ws>` |
| `dotdev gh config get <username\|email>` | Print a single identity field | `--global`, `-w, --workspace <ws>` |
| `dotdev gh config set <username\|email> <value>` | Set a Git identity field | `--global`, `-w, --workspace <ws>` |
| `dotdev gh sign create` | Generate a dedicated `ed25519` SSH signing key | `--key <name>`, `--username <name>`, `--email <email>`, `--global`, `-w, --workspace <ws>` |
| `dotdev gh sign import` | Import an existing private SSH signing key | `--path <file>`, `--key <name>`, `--username <name>`, `--email <email>`, `--global`, `-w, --workspace <ws>` |
| `dotdev gh sign show` | Show signing config and public key | `--global`, `-w, --workspace <ws>` |
| `dotdev gh sign remove` | Remove the configured signing key | `--global`, `-w, --workspace <ws>` |

## Configuration & Maintenance

| Command | Description | Key Flags |
|---|---|---|
| `dotdev config show` | Print global `config.json` (or workspace SSH block with `--ssh`) | `--ssh`, `-w, --workspace <ws>` |
| `dotdev config get <key>` | Print a global configuration value | |
| `dotdev config set <key> <value>` | Update a global value and regenerate `policy.yaml` (`allow_hosts` replaces custom hosts; built-in defaults are always merged on load) | |
| `dotdev config add-host <host>` | Add a host to global `allow_hosts`, lint, and push live to running workspaces | |
| `dotdev config remove-host <host>` | Remove a custom host from global `allow_hosts`, lint, and push live to running workspaces | |
| `dotdev completion <bash\|zsh\|fish\|powershell>` | Generate shell completion scripts (includes `-w`/`--workspace` name completion) | |
| `dotdev doctor` | Run OS-aware host prerequisite checks (Docker Desktop on macOS or Docker Engine + socket permissions on Linux, OpenShell CLI & Docker driver, mTLS gateway via Homebrew or `systemd`, and `allow_driver_config` in platform `gateway.toml` / `gateway.d/*.toml`) | |
| `dotdev update` | Download, verify SHA-256, and replace the binary (`darwin/arm64`, `darwin/amd64`, `linux/amd64`, `linux/arm64`) | `--check` |
| `dotdev version` | Print CLI version and commit metadata | |

## Exit Codes

| Code | Meaning |
|---|---|
| `0` | Success |
| `1` | Runtime error |
| `2` | Flag or usage error |
| Remote code | Propagated directly by `dotdev exec` and `dotdev shell` |
