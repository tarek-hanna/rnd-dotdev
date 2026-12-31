# Security Policy

## Reporting a Vulnerability

Do not open a public GitHub issue for security vulnerabilities.

Report vulnerabilities privately through GitHub Security Advisories:

1. Go to the [Security tab](https://github.com/tarek-hanna/rnd-dotdev/security).
2. Select **Report a vulnerability**.
3. Include a clear description, reproduction steps, and potential impact.

Alternatively, contact the maintainer directly at the email listed in the repository commit history.

## What to Expect

- Initial acknowledgment within a few business days.
- Triage and remediation plan shared privately in the advisory thread.
- Coordinated disclosure after a fix is released.

## Supported Versions

Security fixes apply to the latest release on `main`.

| Version | Supported |
|---|---|
| Latest release (`main`) | Yes |
| Older tags | No |

## Security Model & Scope

`dotdev` isolates AI agent workloads inside OpenShell sandboxes with Landlock, seccomp, default-deny L7 HTTPS egress, and non-root execution (`uid 1000`). See [Architecture & Design](./docs/explanation/architecture.md) for isolation boundaries and design decisions.

Please include reports involving:

- Credential exposure in CLI arguments, logs, or generated config files
- Sandbox policy escapes or unintended host filesystem access
- Supply-chain issues in `install.sh`, the base container image, or GitHub Actions workflows
