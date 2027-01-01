# Specification: `dotdev web` Mission Control Dashboard

> **Status:** Draft (temporary design spec — remove or fold into Diátaxis docs after implementation ships)
> **Scope:** Phase 1 (Read-Only Visibility & Live Logs) + Phase 2 (Interactive Controls, Pairing Auth, Profile & Settings) delivered together in one cohesive release.

---

## 1. Goals & Non-Goals

### Goals

- Provide a single-binary, mobile-friendly **Mission Control** web dashboard via `dotdev web` (strictly `127.0.0.1` by default, with optional private Tailscale HTTPS access via `--remote`).
- Keep authentication **stateless** (no database or session store on disk) while protecting control actions with first-time QR/code pairing, HMAC-signed `HttpOnly` cookies, and CSRF/Origin checks.
- Reuse `dotdev`'s existing Go packages (`internal/openshell`, `internal/config`, `internal/state`, `internal/dockerfile`, `internal/lockfile`) with zero duplicated business logic.
- Compose `Justfile` recipes cleanly across Go and JS/TS (`setup`, `fmt`, `lint`, `test`, `cover`, `build`).
- Ship a responsive UI supporting **Dark** (default), **Light**, and **System** themes, hiding desktop-only actions (such as launching VS Code or Zed on the host Mac) when viewed from mobile devices.

### Non-Goals (Deferred to Future Phases)

- Background daemon mode (`dotdev web` runs strictly in the foreground and cleans up on `Ctrl+C` / `SIGTERM`).
- Creating or displaying raw secret values over HTTP (`dotdev creds set` and SSH private keys remain CLI-only).
- Interactive in-browser PTY terminal emulator (users continue using `dotdev shell` or host editors).
- Automated `.dotdev.yml` drift detection and 1-click blocked-domain allowlisting from log lines (Phase 3).

---

## 2. CLI Surface & Lifecycle

```bash
dotdev web                      # Bind 127.0.0.1:7777 (or next free port), print pairing QR & code
dotdev web --port 8090          # Bind explicit loopback port 127.0.0.1:8090
dotdev web --remote             # Also expose privately via `tailscale serve` (HTTPS) + print remote QR
dotdev web --remote --https-port 8445
dotdev web --read-only          # Monitoring mode: reject all mutating API calls with HTTP 403
dotdev web --no-open            # Do not auto-open browser on macOS
```

### Foreground Lifecycle

1. Resolve loopback bind address `127.0.0.1:<port>` (default `7777`; if `--port` is omitted and `7777` is busy, probe sequentially up to `7799`).
2. Generate an in-memory 32-byte random HMAC-SHA256 signing key and an initial pairing token + short code (TTL: 5 minutes).
3. If `--remote` is set:
   - Locate `tailscale` via `openshell.LookPathTailscale()` and resolve MagicDNS name via `openshell.TailscaleDNSName()`.
   - Pick the next free HTTPS port (or use `--https-port`) and configure private `tailscale serve --bg --https=<httpsPort> http://127.0.0.1:<port>` (never `funnel`).
4. Print startup banner to stdout:
   - Local URL (`http://127.0.0.1:<port>`)
   - Remote Tailscale URL (`https://<magic-dns>:<httpsPort>`) when `--remote` is enabled
   - Human-readable short pairing code (`XXXX-XXXX`, expires in 5 minutes)
   - Compact UTF-8 half-block QR code encoding `<primaryURL>/login#code=<oneTimeToken>`
5. Listen for `SIGINT` / `SIGTERM`:
   - Gracefully shut down the HTTP server (canceling active SSE streams).
   - If `--remote` was started, run `tailscale serve --https=<httpsPort> off` automatically before exiting.

---

## 3. Security & Stateless Authentication

### Threat Model

- **Localhost probing / DNS rebinding / CSRF:** Malicious tabs open in the user's browser must not be able to read workspace metadata or invoke mutating endpoints (`rebuild`, `add-host`, `expose`).
- **Tailnet lateral access:** Even within a private tailnet, opening the URL without pairing must not grant control.
- **Secret isolation:** Raw API tokens (`GH_TOKEN`, `OPENROUTER_API_KEY`, etc.) and SSH private signing keys must never cross the HTTP boundary.

### Stateless Auth Design

| Mechanism | Details |
|---|---|
| **Signing key** | 32-byte `crypto/rand` key held strictly in memory (`[]byte`). Restarting `dotdev web` or calling `POST /api/auth/revoke-all` rotates the key, instantly invalidating all paired browsers with zero persistence. |
| **Pairing token (QR)** | 32-byte random URL-safe token encoded in the URL **fragment** (`<url>/login#code=<token>`) so it is never sent to HTTP logs or `Referer` headers. Single-use, 5-minute TTL. |
| **Manual short code** | 8-character Crockford Base32 code (`XXXX-XXXX`, 40 bits entropy) with 5-minute TTL, constant-time comparison (`crypto/subtle`), and sliding-window rate limit (max 5 failed attempts per minute per client IP). |
| **Session cookie** | `dotdev_session=<base64url(jsonPayload)>.<base64url(hmacSHA256)>`. Payload: `{ "iat": unix, "exp": unix, "via": "local" \| "remote" }` (12-hour TTL). Flags: `HttpOnly; SameSite=Strict; Path=/` plus `Secure` whenever served over HTTPS or `--remote`. |
| **CSRF protection** | Every `POST`, `PUT`, `PATCH`, and `DELETE` endpoint requires header `X-Dotdev-CSRF: 1` and validates `Origin` (when present) matches the expected `Host`. No wildcard CORS headers are ever sent. |
| **Read-only mode** | `--read-only` sets a server-wide flag rejecting all non-auth mutating routes with `403 Forbidden` and exposing `readOnly: true` in `/api/auth/me` so the UI hides write controls cleanly. |
| **Content Security Policy** | Strict response headers: `Content-Security-Policy: default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'`, `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer`. |

### QR Code Library Choice

Use **`rsc.io/qr`** (BSD-3-Clause, pure Go, zero transitive dependencies):

- Terminal QR rendering (~25 lines in `internal/web/qr.go`): compact UTF-8 half-block characters (`▀`, `▄`, `█`, space) so it fits cleanly in standard macOS terminal windows.
- Browser "Pair another device" modal (~20 lines in `internal/web/qr.go`): renders an inline `<svg>` directly from the QR matrix (`GET /api/auth/pair-code` → returns `{ code, url, expiresAt, svg }`), avoiding any extra npm QR dependency.

---

## 4. Backend Architecture (`internal/web/`)

### Package Layout

```text
internal/
  web/
    embed.go                 //go:embed dist/* + SPA fallback handler
    server.go                HTTP router, middleware (auth, CSRF, Host/Origin, security headers, read-only)
    auth.go                  HMAC cookie signing/verification, pairing code store (in-memory), rate limiter
    qr.go                    Terminal UTF-8 QR & inline SVG QR via rsc.io/qr
    service.go               Adapter over internal/openshell, internal/config, internal/state
    handlers_auth.go         /api/auth/*
    handlers_system.go       /api/system/* (doctor, version, health)
    handlers_workspaces.go   /api/workspaces/* (list, detail, start, stop, restart, rebuild, stop-all, editor)
    handlers_ports.go        /api/workspaces/{name}/ports/* (list, expose, stop, stop-all)
    handlers_logs.go         /api/logs/stream (SSE over openshell logs)
    handlers_profile.go      /api/profile/* (git identity, signing pubkey, session info)
    handlers_settings.go     /api/settings/* (global allow_hosts, allow_registries, image)
    *_test.go                Unit tests for auth, CSRF, read-only, QR, handlers
  cli/
    web.go                   `dotdev web` Cobra command & Tailscale lifecycle
```

### Shared Logic Refactor

Extract reusable workspace-resolution and lifecycle helpers currently private to `internal/cli/` (such as `resolveWorkspace`, `isSandboxRunning`, `startWorkspacePorts`, `stopWorkspaceForwards`, `formatWorkspacePorts`, and editor launch preparation) into shared internal helpers so `internal/cli` and `internal/web` execute the exact same code paths.

### API Specification

All JSON endpoints return `{ "error": "..." }` on failure with standard HTTP status codes (`400`, `401`, `403`, `404`, `409`, `429`, `500`).

#### Auth Endpoints

| Method | Path | Auth | Purpose |
|---|---|---|---|
| `GET` | `/api/auth/me` | Optional | Returns `{ authenticated, readOnly, via, expiresAt, tailscaleUser, hostCapabilities }` |
| `POST` | `/api/auth/pair` | Public (CSRF) | Accepts `{ code }` (QR token or short code); sets `dotdev_session` cookie |
| `POST` | `/api/auth/logout` | Cookie + CSRF | Clears `dotdev_session` cookie |
| `POST` | `/api/auth/pair-code` | Cookie + CSRF | Generates a fresh 5-minute pairing token + short code + inline SVG QR for pairing another device |
| `POST` | `/api/auth/revoke-all` | Cookie + CSRF | Rotates in-memory HMAC signing key and clears current cookie |

#### System & Fleet Endpoints

| Method | Path | Auth | Purpose |
|---|---|---|---|
| `GET` | `/api/system/info` | Cookie | Version, commit, `readOnly`, remote URL (if active), doctor summary |
| `GET` | `/api/system/doctor` | Cookie | Full `openshell.Client.RunDoctorChecks` results |
| `GET` | `/api/workspaces` | Cookie | All tracked workspaces with live sandbox status, image, volumes, active ports, active remotes |
| `GET` | `/api/workspaces/{name}` | Cookie | Detailed view: status, `.dotdev.yml` (packages, binaries, declared ports, allow_registries, allow_hosts), effective merged policy (`allow_hosts`, `binaries`), attached credential metadata (names + allowed hosts only), effective Git signing identity/public key, active ports, active remotes |
| `POST` | `/api/workspaces/stop-all` | Cookie + CSRF | Stops all running workspaces (mirrors `dotdev stop --all`) |
| `POST` | `/api/workspaces/{name}/start` | Cookie + CSRF | Starts workspace & declared `network.ports` (SSE stream of progress or JSON result) |
| `POST` | `/api/workspaces/{name}/stop` | Cookie + CSRF | Stops sandbox & workspace port forwards |
| `POST` | `/api/workspaces/{name}/restart` | Cookie + CSRF | Restarts sandbox |
| `POST` | `/api/workspaces/{name}/rebuild` | Cookie + CSRF | Validates `.dotdev.yml`, lints policy, rebuilds sandbox (SSE progress stream) |
| `POST` | `/api/workspaces/{name}/editor/{target}` | Cookie + CSRF | Launches `vscode` or `zed` on the host Mac (desktop clients only) |

#### Ports Endpoints

| Method | Path | Auth | Purpose |
|---|---|---|---|
| `GET` | `/api/workspaces/{name}/ports` | Cookie | Active forwards (`hostPort`, `sandboxPort`, `source`, `url`) |
| `POST` | `/api/workspaces/{name}/ports` | Cookie + CSRF | Body `{ "ports": ["4200"] }` — validates via `ParsePortMappings` and starts loopback forward(s) |
| `DELETE` | `/api/workspaces/{name}/ports/{port}` | Cookie + CSRF | Stops specific host port forward (`all` stops all forwards for workspace) |

#### Logs Endpoint (SSE)

| Method | Path | Auth | Purpose |
|---|---|---|---|
| `GET` | `/api/logs/stream` | Cookie | Query params: `workspace`, `source` (`gateway`\|`sandbox`\|`all`), `level`, `lines` (default `100`), `since`. Streams `openshell logs --tail` lines as `event: log` SSE frames with keepalive pings every 15s. |

#### Profile & Settings Endpoints

| Method | Path | Auth | Purpose |
|---|---|---|---|
| `GET` | `/api/profile` | Cookie | Global Git identity (`username`, `email`), signing key alias + public key (never private key), session metadata |
| `PUT` | `/api/profile/git` | Cookie + CSRF | Updates global Git `username` and/or `email` (`SaveGHConfig` + sync running workspaces) |
| `GET` | `/api/settings` | Cookie | Global `openshell/config.json`: `image`, `allow_registries`, `allow_hosts` partitioned into `{ host, isDefault }` |
| `PUT` | `/api/settings` | Cookie + CSRF | Updates `allow_registries` or `image`, regenerates & lints policy, pushes live to running workspaces |
| `POST` | `/api/settings/allow-hosts` | Cookie + CSRF | Adds a custom host via `AddAllowHost`, lints, and pushes live |
| `DELETE` | `/api/settings/allow-hosts/{host}` | Cookie + CSRF | Removes a custom host via `RemoveAllowHost` (rejects built-in defaults with `400`), lints, and pushes live |

---

## 5. Frontend Architecture (`web/`)

### Stack & Toolchain

- **Runtime & package manager:** Bun (`bun install`, `bun run build`, `bun test`)
- **Bundler & dev server:** Vite (`port: 5173`, `--host 0.0.0.0` inside sandbox for HMR over `dotdev expose 5173`)
- **Framework:** React 19 + TypeScript (strict mode)
- **Styling:** Tailwind CSS v4 (`@tailwindcss/vite`) with CSS custom properties for Dark/Light tokens
- **Icons:** `lucide-react`
- **Testing:** Vitest + `@testing-library/react` + `jsdom` (run via `bun run test`)
- **Linting & formatting:** Biome (single fast binary for JS/TS lint + format, zero ESLint/Prettier config sprawl) + `tsc --noEmit`

### Directory Layout

```text
web/
  package.json
  bun.lock
  tsconfig.json
  vite.config.ts             Builds to ../internal/web/dist; proxies /api -> http://127.0.0.1:7777 in dev
  biome.json
  index.html                 Includes tiny inline theme-init script to prevent light/dark flash
  src/
    main.tsx
    App.tsx                  Client-side router + AuthProvider + ThemeProvider + ToastProvider
    api/
      client.ts              Typed fetch wrapper (auto-attaches X-Dotdev-CSRF: 1, handles 401 -> /login)
      types.ts               Shared TypeScript interfaces matching Go JSON structs
      sse.ts                 EventSource helper with reconnect/pause support
    hooks/
      useClientCapabilities.ts  Detects mobile/touch vs desktop host client to hide unsupported actions
      useTheme.ts            Dark (default) | Light | System (persisted in localStorage)
    components/
      Layout.tsx             Desktop collapsible sidebar + Mobile bottom tab bar
      StatusBadge.tsx
      ActionOutputModal.tsx  Streams live SSE output for Start/Rebuild actions
      PairDeviceModal.tsx    Displays inline SVG QR + short code + countdown timer
      ConfirmDialog.tsx
    pages/
      LoginPage.tsx          First-time pairing (auto-submits #code=... via POST, or manual short-code form)
      FleetPage.tsx          Host health bar + workspace cards + quick controls + Stop All
      WorkspaceDetailPage.tsx  Volumes, .dotdev.yml summary, effective policy, Ports manager, Creds, Signing
      LogsPage.tsx           Live SSE log console with workspace/source/level/search filters
      ProfilePage.tsx        Git identity editor, SSH public key copy, session info, Pair Device, Revoke All
      SettingsPage.tsx       Theme toggle (Dark/Light/System), allow_hosts manager, allow_registries, image, doctor
```

### Mobile-First & Host-Capability Rules

- **Navigation:**
  - `md` and up (`>= 768px`): left sidebar with links to **Fleet**, **Logs**, **Profile**, **Settings**, plus live host health pill.
  - Below `md` (`< 768px`): compact top header + fixed bottom tab bar (44px+ touch targets, safe-area inset padding for iOS Safari/PWA).
- **Hide unsupported actions on mobile:**
  - `useClientCapabilities()` checks both client platform/pointer (`matchMedia('(pointer: coarse)')` / mobile UA) and whether the UI is accessed via a desktop loopback host.
  - **Hidden on mobile:** `"Open in VS Code"` and `"Open in Zed"` buttons, and `http://127.0.0.1:<port>` host-loopback links (shown as non-clickable port badges on remote mobile since `127.0.0.1` on a phone refers to the phone, not the Mac; Tailscale HTTPS remote URLs remain clickable!).
- **Theming:**
  - Default: **Dark** (high-contrast mission-control slate/zinc palette with crisp status accents).
  - Options: **Dark**, **Light**, **System** (selectable in Settings and quick-toggle in header/sidebar).

### Go Embedding Strategy (`internal/web/embed.go`)

- Vite builds production assets directly into `internal/web/dist/`.
- Commit a tiny `internal/web/dist/index.html` placeholder (ignored for real builds or overwritten by `just build-js`, with `internal/web/dist/assets/` gitignored) so `go test ./...` and `go vet ./...` always succeed even before running `just build-js`.
- `embed.go` serves static files from `//go:embed all:dist` and falls back to `dist/index.html` for client-side SPA routes (never for `/api/*`, which always returns JSON `404`).

---

## 6. Composed `Justfile` Recipes & Workspace / CI Updates

### Composed `Justfile` Structure

```makefile
# Dependencies
setup-go:
    go mod download && go mod tidy

setup-js:
    cd web && bun install --frozen-lockfile

setup: setup-go setup-js

# Formatting
fmt-go:
    gofmt -w .

fmt-js:
    cd web && bun run fmt

fmt: fmt-go fmt-js

# Linting & typechecking
lint-go:
    go vet ./...
    @if command -v golangci-lint >/dev/null 2>&1; then golangci-lint run; else echo "golangci-lint not installed; skipping"; fi

lint-js:
    cd web && bun run lint && bun run typecheck

lint: lint-go lint-js

# Unit tests
test-go *ARGS:
    go test {{ARGS}} ./...

test-js *ARGS:
    cd web && bun run test {{ARGS}}

test: test-go test-js

# Coverage
cover-go:
    go test -race -covermode=atomic -coverprofile=coverage.out ./...
    go tool cover -func=coverage.out

cover-js:
    cd web && bun run test:coverage

cover: cover-go cover-js

cover-check: cover-go
    @if command -v go-test-coverage >/dev/null 2>&1; then go-test-coverage --config=.testcoverage.yml; else echo "go-test-coverage not installed; skipping"; fi

# Build (JS bundle first so //go:embed picks up fresh assets)
build-js:
    cd web && bun run build

build-go:
    go build -ldflags "-X dotdev/internal/version.Version={{version}} -X dotdev/internal/version.Commit={{commit}}" -o dotdev ./cmd/dotdev

build: build-js build-go

# Local frontend HMR development against `dotdev web` API
dev-web:
    cd web && bun run dev --host 0.0.0.0 --port 5173
```

### `.dotdev.yml` Sandbox Updates

Update `.dotdev.yml` for local development inside the `rnd-dotdev` sandbox:

- Add `unzip` (if needed for Bun installer) or install Bun in `/home/agent/.bun/bin/bun`.
- Add `/home/agent/.bun/bin/bun` under `network.binaries`.
- Add `"5173"` (Vite dev server + HMR) and `"7777"` (`dotdev web` API) under `network.ports`.
- Note: `registry.npmjs.org` is already in `defaultAllowHosts`.

### CI & Linting Updates

- **`.github/workflows/check.yml`**, **`release.yml`**, **`coverage.yml`**: add pinned `oven-sh/setup-bun` step, run `just setup-js`, `just lint`, `just test`, and `just build` (ensuring `release.yml` embeds the compiled React app in every macOS release binary!).
- **`.github/dependabot.yml`**: add `npm` ecosystem targeting `/web` with the same 7-day cooldown.
- **`.markdownlint-cli2.jsonc`**: ignore `**/node_modules` and `internal/web/dist`.
- **`.gitignore`**: ignore `web/node_modules`, `web/coverage`, and `internal/web/dist/assets`.
- **`.testcoverage.yml`**: add per-file override thresholds for new `internal/web/*.go` files once baseline is measured.

---

## 7. Implementation Milestones (Single PR / Phased Commits)

1. **Toolchain & Composed `Justfile`**: Update `.dotdev.yml`, `Justfile`, `.gitignore`, `.markdownlint-cli2.jsonc`, and scaffold `web/` (Bun + Vite + React + TypeScript + Tailwind + Biome + Vitest).
2. **Backend Core (`internal/web/`)**: Implement `auth.go` (stateless HMAC cookies, pairing code + rate limiting), `qr.go` (`rsc.io/qr` terminal + SVG), `server.go` (middleware, CSRF, CSP, `--read-only`), and `embed.go`, with thorough unit tests.
3. **Backend API & CLI (`internal/web/handlers_*.go` + `internal/cli/web.go`)**: Extract shared workspace helpers from `internal/cli`, wire all REST + SSE endpoints (fleet, workspace lifecycle, ports, logs, profile, settings), and add `dotdev web` command with `--remote` Tailscale Serve + clean signal teardown.
4. **Frontend UI (`web/src/`)**: Build Layout (desktop sidebar + mobile bottom nav), ThemeProvider (Dark/Light/System), AuthProvider + `LoginPage`, `FleetPage`, `WorkspaceDetailPage`, `LogsPage`, `ProfilePage`, and `SettingsPage` — plus Vitest component tests.
5. **CI, Docs & Verification**: Update `check.yml`, `release.yml`, `coverage.yml`, `dependabot.yml`, `README.md`, `docs/reference/cli.md`, `CHANGELOG.md`, and `AGENTS.md`; run `just fmt && just lint && just test && just build` and `just docs-lint`.
