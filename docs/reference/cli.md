# CLI Reference

Most workspace commands accept `-n` / `--name <workspace>` to target a workspace from any directory.

## Workspace Lifecycle

| Command | Description | Key Flags |
|---|---|---|
| `dotdev init` | Scaffold `.dotdev.yml`, `.dotdev.lock`, and update `.gitignore` | |
| `dotdev start` | Create and start the workspace sandbox and persistent volumes | `-n, --name <ws>` |
| `dotdev stop` | Stop the sandbox (preserves state and volumes) | `-n, --name <ws>` |
| `dotdev restart` | Restart the sandbox (does not reload `.dotdev.yml`) | `-n, --name <ws>` |
| `dotdev rebuild` | Validate `.dotdev.yml`, then recreate the sandbox (volumes and creds preserved) | `-n, --name <ws>` |
| `dotdev status` | Show gateway, sandbox, volume, and credential status | `-n, --name <ws>` |
| `dotdev list` (`ls`) | List all tracked workspaces | |
| `dotdev delete` | Remove the sandbox and managed SSH block (preserves volumes by default) | `-n, --name <ws>`, `--volumes`, `--force` |

## Execution & Agents

| Command | Description | Key Flags |
|---|---|---|
| `dotdev exec <cmd...>` | Run a command inside `/workspace` (`SetInterspersed(false)`) | `-n, --name <ws>` |
| `dotdev shell` | Open an interactive shell inside `/workspace` | `-n, --name <ws>` |
| `dotdev agent opencode` | Launch OpenCode CLI | `-n, --name <ws>`, `--remote` |
| `dotdev agent agy` | Launch Antigravity CLI (`agy`) | `-n, --name <ws>` |
| `dotdev agent copilot` | Launch GitHub Copilot CLI | `-n, --name <ws>` |
| `dotdev remote stop opencode` | Tear down Tailscale serve rule and port forward | `-n, --name <ws>` |

## Host Editors

| Command | Description | Key Flags |
|---|---|---|
| `dotdev editor vscode` | Connect VS Code Remote-SSH over `openshell ssh-proxy` | `-n, --name <ws>`, `--path <abs-dir>` (default `/workspace/projects`) |
| `dotdev editor zed` | Connect Zed Remote Development over SSH | `-n, --name <ws>`, `--path <abs-dir>` (default `/workspace/projects`) |

## Credentials

Raw secret values are never accepted on CLI arguments. Use the hidden prompt, `--from-env`, or `--stdin`.

| Command | Description | Key Flags |
|---|---|---|
| `dotdev creds set <KEY>` | Register a credential (global by default) | `--global`, `--workspace <ws>`, `--allow-host <host>`, `--from-env <VAR>`, `--stdin` |
| `dotdev creds list` | List tracked credentials (names and allowed hosts only) | |
| `dotdev creds remove <KEY>` | Remove a credential | `--workspace <ws>`, `--force` |

## GitHub Identity & Commit Signing

Global by default under `~/.config/dotdev/openshell/gh/`. Pass `-n <ws>` to override per workspace.

| Command | Description | Key Flags |
|---|---|---|
| `dotdev gh config show` | Show configured Git username and email | `--global`, `-n, --name <ws>` |
| `dotdev gh config get <username\|email>` | Print a single identity field | `--global`, `-n, --name <ws>` |
| `dotdev gh config set <username\|email> <value>` | Set a Git identity field | `--global`, `-n, --name <ws>` |
| `dotdev gh sign create` | Generate a dedicated `ed25519` SSH signing key | `--key <name>`, `--username <name>`, `--email <email>`, `--global`, `-n, --name <ws>` |
| `dotdev gh sign import` | Import an existing private SSH signing key | `--path <file>`, `--key <name>`, `--username <name>`, `--email <email>`, `--global`, `-n, --name <ws>` |
| `dotdev gh sign show` | Show signing config and public key | `--global`, `-n, --name <ws>` |
| `dotdev gh sign remove` | Remove the configured signing key | `--global`, `-n, --name <ws>` |

## Configuration & Maintenance

| Command | Description | Key Flags |
|---|---|---|
| `dotdev config show` | Print global `config.json` (or workspace SSH block with `--ssh`) | `--ssh`, `-n, --name <ws>` |
| `dotdev config get <key>` | Print a global configuration value | |
| `dotdev config set <key> <value>` | Update a global value and regenerate `policy.yaml` (`allow_hosts` replaces the list) | |
| `dotdev doctor` | Verify host prerequisites (Docker Desktop, OpenShell, mTLS gateway, `allow_driver_config`) | |
| `dotdev update` | Download, verify SHA-256, and replace the binary | `--check` |
| `dotdev version` | Print CLI version and commit metadata | |

## Exit Codes

| Code | Meaning |
|---|---|
| `0` | Success |
| `1` | Runtime error |
| `2` | Flag or usage error |
| Remote code | Propagated directly by `dotdev exec` and `dotdev shell` |
