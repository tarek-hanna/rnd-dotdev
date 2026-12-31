# Set Up Remote OpenCode Access

Expose a workspace's OpenCode server over a private Tailscale HTTPS endpoint and print a pairing URL.

```bash
dotdev agent --remote opencode -w <workspace>
```

Stop the remote session and remove the Tailscale serve rule when finished:

```bash
dotdev remote stop opencode -w <workspace>
```

## Prerequisites

- [Tailscale](https://tailscale.com/) installed and signed in on your macOS host
- OpenCode running inside the workspace sandbox

## Run Multiple Concurrent Workspaces

`dotdev` tracks active remotes in `~/.config/dotdev/openshell/config.json` and automatically selects the next free Tailscale HTTPS port starting at `8443`, so multiple workspaces can run remote OpenCode sessions concurrently without port conflicts.

## Clean Up on Workspace Delete

Running `dotdev delete -w <workspace>` automatically tears down that workspace's remote Tailscale serve rules and port forward entries.
