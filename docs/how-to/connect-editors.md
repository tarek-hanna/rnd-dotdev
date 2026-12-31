# Connect VS Code and Zed over SSH

Open your workspace's `/workspace/projects` directory in a host editor over OpenShell's SSH proxy without exposing ports or widening network policy.

```bash
dotdev editor vscode -w <workspace>
dotdev editor zed -w <workspace>
```

Pass `--path /workspace` (or any absolute path inside the sandbox) to override the default `/workspace/projects` directory.

## How It Works

1. `dotdev editor` ensures the gateway and sandbox are running.
2. It fetches the sandbox SSH config from `openshell sandbox ssh-config <sandbox>` and writes a marker-delimited block to `~/.config/dotdev/openshell/ssh_config` (`0600`).
3. On the first run, it prepends a single `Include` line at the top of `~/.ssh/config` (preserving existing dotfiles symlinks and quoting paths with spaces).
4. It launches VS Code or Zed targeting the generated OpenShell SSH host alias.
5. `dotdev delete` removes the workspace's managed block automatically.

Remote editor servers (`vscode-server`, `zed-remote-server`) are intentionally ephemeral and are not persisted inside `/workspace/config`.

## VS Code Setup

1. Ensure the `code` command is installed in `PATH` (Command Palette → **Shell Command: Install 'code' command in PATH**). On macOS, `dotdev` also checks `/Applications/Visual Studio Code.app/Contents/Resources/app/bin/code`.
2. Add this setting to your host VS Code `settings.json` so server downloads happen on the host rather than inside the isolated sandbox:

   ```json
   {
     "remote.SSH.localServerDownload": "always"
   }
   ```

3. Launch VS Code:

   ```bash
   dotdev editor vscode -w <workspace>
   ```

## Zed Setup

1. Ensure the `zed` command is installed in `PATH` (Command Palette → **cli: install**). On macOS, `dotdev` also checks `/Applications/Zed.app/Contents/MacOS/cli`.
2. Configure `upload_binary_over_ssh` in your host Zed `settings.json` so the remote server uploads over SSH:

   ```json
   {
     "ssh_connections": [
       {
         "host": "openshell-dotdev-<workspace>.default",
         "upload_binary_over_ssh": true
       }
     ]
   }
   ```

3. Launch Zed:

   ```bash
   dotdev editor zed -w <workspace>
   ```

## Inspect SSH Config Without Launching an Editor

Print the raw editor-agnostic SSH block without modifying `~/.ssh/config`:

```bash
dotdev config show --ssh -w <workspace>
```

## Troubleshooting

- **Missing remote extensions or LSPs:** Default-deny egress blocks extensions from downloading runtime binaries inside the sandbox. Install toolchains in `.dotdev.yml` (`packages:`) or opt in to specific hosts and binaries explicitly.
- **Stale host key or missing alias after rebuild:** Re-run `dotdev editor vscode` (or `zed`) to refresh the managed SSH block in `~/.config/dotdev/openshell/ssh_config`.
