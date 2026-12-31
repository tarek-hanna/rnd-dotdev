# Configure SSH Commit Signing

Configure Git identity and SSH commit signing for commits created inside `dotdev` sandboxes.

```bash
dotdev gh config set username "Your Name"
dotdev gh config set email "you@example.com"
dotdev gh sign create
```

`dotdev gh` defaults to global scope (`~/.config/dotdev/openshell/gh/`, `0700` dir, `0600` key) so every workspace uses the same signing identity. Pass `-n <workspace>` to override a single workspace.

## Option 1: Generate a Dedicated Signing Key

Create a new `ed25519` signing key (recommended over reusing your host SSH auth key):

```bash
dotdev gh sign create --key signing_ed25519
```

Optional identity flags can be passed inline:

```bash
dotdev gh sign create --key signing_ed25519 --username "Your Name" --email "you@example.com"
```

## Option 2: Import an Existing Key

Import a local private key file into `dotdev`'s managed store (never mounted from host `~/.ssh`):

```bash
dotdev gh sign import --path /path/to/signing_ed25519 --key signing_ed25519
```

`dotdev` warns if you import a default host authentication key.

## Register the Public Key on GitHub

Print the configured signing config and public key:

```bash
dotdev gh sign show
```

Add the public key in GitHub under **Settings → SSH and GPG keys → New SSH key** with **Key type: Signing Key**.

## Inspect or Remove Configuration

```bash
dotdev gh config show
dotdev gh config get username
dotdev gh config get email
dotdev gh sign remove
```

To target a single workspace instead of global defaults, append `-n <workspace>`.

## Apply to Existing Workspaces

`dotdev` syncs the key and `/workspace/config/gitconfig` (`gpg.format = ssh`, `commit.gpgsign = true`) into sandboxes over stdin and symlinks `~/.gitconfig` during provisioning. Run `dotdev rebuild -n <workspace>` after changing signing configuration.
