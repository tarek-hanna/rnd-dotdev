# Customize a Workspace

Extend a workspace with system packages, extra outbound HTTPS hosts, user-space toolchains, or workspace-scoped credentials using `.dotdev.yml`.

## 1. Edit `.dotdev.yml`

Open `.dotdev.yml` in the workspace root. Example:

```yaml
name: my-workspace

packages:
  - build-essential
  - libsqlite3-dev

network:
  allow_registries: false
  allow_hosts:
    - api.nuget.org
  binaries:
    - /home/agent/.local/go/bin/go

creds:
  global:
    - OPENROUTER_API_KEY
    - GH_TOKEN
  workspace:
    - MY_WORKSPACE_TOKEN
```

See the [Configuration Reference](../reference/configuration.md) for all keys and defaults.

## 2. Rebuild to Apply Changes

`dotdev restart` does not reload `.dotdev.yml`. Run `dotdev rebuild` to recreate the sandbox while preserving `/workspace/projects` and `/workspace/config`:

```bash
dotdev rebuild
```

`dotdev rebuild` validates `.dotdev.yml`, package names, and the image before deleting the existing sandbox.

## 3. Add a Workspace-Scoped Credential

Store a credential isolated to a single workspace instead of globally:

```bash
dotdev creds set MY_WORKSPACE_TOKEN --workspace my-workspace --allow-host api.example.com
```

List or remove credentials:

```bash
dotdev creds list
dotdev creds remove MY_WORKSPACE_TOKEN --workspace my-workspace
```

## Multi-Repo (Meta-Repo) Pattern

To give one agent concurrent context across multiple repositories (for example, backend, frontend, and docs):

1. Create a lightweight umbrella repository containing `.dotdev.yml` and a `Justfile`.
2. Initialize and start it with `dotdev init && dotdev start`.
3. Clone member repositories side-by-side under `/workspace/projects/`.
4. Keep unrelated projects in separate workspaces so credentials and policies stay isolated.
