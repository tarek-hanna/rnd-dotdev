# Specification: `dotdev web` ACP-Native Agent Control Plane

> **Status:** Active implementation spec (temporary — remove or fold into Diátaxis docs once shipped)
> **Scope:** Unified live interaction, per-workspace session & history views tagged by agent type (`opencode`, `agy`, `copilot`), 1-tap approvals, live Git diffs, and idempotent token/context/cost/tool metrics inside `dotdev web` Mission Control.

---

## 1. Overview & Core Decisions

All three `dotdev`-supported agent CLIs natively implement the **Agent Client Protocol (ACP, JSON-RPC 2.0 over stdio, `protocolVersion: 1`)**:

- **`opencode`**: `opencode acp` (`loadSession`, `list`, `resume`, `fork`, `delete`, `_meta.steering`)
- **`agy`**: `agy acp --stdio` (`loadSession`, `list`, `resume`, `fork`, `_meta.antigravity.turnUsage`)
- **`copilot`**: `copilot --acp` (`loadSession`, `list`, `contextTier`, `elicitation.form`, `_meta.steering`)

Instead of maintaining separate custom scrapers or wrestling with narrow mobile `tmux` + `xterm.js` TUIs, Mission Control runs a single shared Go **ACP JSON-RPC 2.0 engine (`internal/agent/`)** over `openshell sandbox exec --no-tty` and exposes it through Mission Control's existing **REST + SSE** security boundary.

### Key Architectural Wins

- **Zero new `go.mod` dependencies:** Uses Go stdlib (`os/exec`, `bufio`, `encoding/json`, `net/http`) only.
- **Zero Dockerfile / base-image changes:** Works immediately on existing sandboxes; all three binaries are already in `DefaultBinaries()` (`internal/openshell/config.go`).
- **Zero WebSocket / CSWSH surface:** Reuses `localhost` cookie isolation, `dotdev_session` + `sessions.json`, `X-Dotdev-CSRF: 1`, `Origin` checks, `--read-only`, and per-session/`RevokeAll` SSE teardown.
- **Unified Live Interaction + Per-Workspace Tagged History:** One consistent desktop & mobile UI across `opencode`, `agy`, and `copilot`, with per-workspace session lists & archived history clearly tagged by agent type (`opencode` | `agy` | `copilot`).
- **Idempotent Usage & Activity Metrics:** Combines guaranteed host-measured stats (turns, duration, tool counts, Git diff impact) with normalized ACP-reported token, context window %, and USD cost metrics keyed by `(sessionId, turnId)`.

---

## 2. Architecture & Data Model

```text
[Phone (Tailscale HTTPS) / Desktop Browser (http://localhost:7777)]
        │  REST JSON (X-Dotdev-CSRF: 1) + SSE (EventSource / Last-Event-ID)
        ▼
[dotdev web — Go Host Server (internal/web + internal/agent)]
        │  • Existing middleware (localhost isolation, dotdev_session, CSRF, --read-only)
        │  • AgentManager (runtime registry, SSE fan-out, per-session & RevokeAll teardown)
        │  • ACPClient (JSON-RPC 2.0 NDJSON stdio client + thin per-agent Driver)
        │  • Host index: ~/.config/dotdev/openshell/workspaces/<ws>/agent-sessions.json (0600)
        │  • Host metrics rollup: ~/.config/dotdev/openshell/agent-metrics.json (0600)
        ▼  openshell sandbox exec --name dotdev-<ws> --workdir <dir> --no-tty -- <agent> <acp...>
[OpenShell Sandbox Container (uid 1000, Landlock + default-deny L7 proxy)]
        │  • Native agent state: /workspace/config/{opencode-data,antigravity,gemini,copilot}
        │  • Full session journal: /workspace/config/agent-sessions/<id>/{meta.json,events.jsonl} (0600)
        │  • Codebase untouched: /workspace/projects/<repo>
```

### Two-Tier Storage (Safe Across Stopped Workspaces & Rebuilds)

1. **Host-Side Authoritative Index & Metrics (`~/.config/dotdev/openshell/`, `0700` dir / `0600` atomic writes):**
   - `workspaces/<ws>/agent-sessions.json`: Non-secret session summaries (`id`, `workspace`, `agent`, `nativeSessionId`, `title`, `workdir`, `model`, `mode`, `status`, `createdAt`, `updatedAt`, `archivedAt`, `metrics`). Authoritative for listing active & historical sessions per workspace—even when the sandbox is stopped—and immune to tampering by sandboxed agents.
   - `agent-metrics.json`: Idempotent map keyed by `<sessionId>:<turnId>` storing per-turn numeric summaries (`ts`, `workspace`, `agent`, `model`, `inputTokens`, `outputTokens`, `cachedReadTokens`, `reasoningTokens`, `contextUsed`, `contextLimit`, `costUsd`, `costReported`, `durationMs`, `toolCalls`, `toolErrors`, `filesChanged`, `linesAdded`, `linesRemoved`) — zero prompts, zero secrets.
2. **Host-Side Full Event Journal (`~/.config/dotdev/openshell/workspaces/<ws>/agent-journals/<id>.jsonl`, `0600`):**
   - Monotonic `seq`-numbered `NormalizedEvent` records stored on the host (capped per-event output at 256 KiB; safe from sandbox symlink/FIFO tampering, immediately readable even when a workspace is stopped, and deleted on session purge or workspace delete).
   - Native agent state continues persisting in `/workspace/config/{opencode-data,antigravity,gemini,copilot}` inside the sandbox so `session/load` and CLI handoff (`opencode -s`, `agy -r`, `copilot --resume=`) survive `dotdev rebuild`.

### Shared ACP Engine + Thin Drivers (`internal/agent/`)

```text
internal/agent/
  types.go          AgentKind, SessionStatus, NormalizedEvent, TurnMetrics, SessionSummary, SessionDetail, MetricsSummary
  driver.go         Driver interface + opencode, agy, copilot driver profiles (argv, init caps, usage/error normalization)
  protocol.go       JSON-RPC 2.0 NDJSON transport (request/response correlation, notifications, server->client RPCs)
  store.go          Atomic 0600 persistence for agent-sessions.json, agent-journals/<id>.jsonl, and idempotent agent-metrics.json
  manager.go        AgentManager: spawn/resume/prompt/steer/approve/elicit/cancel/config/archive/diff + SSE subscriptions + idle/shutdown cleanup
  discover.go       Concurrent ACP `session/list` discovery across opencode/agy/copilot + tracked session cross-referencing
  *_test.go         Comprehensive race-tested unit tests with fake stdio ACP server (zero external LLM calls)
```

### Normalized Event Schema

| Event Type | Payload |
|---|---|
| `session.status` | `{ status: "starting" \| "idle" \| "working" \| "waiting_approval" \| "waiting_input" \| "failed" \| "archived", reason? }` |
| `message.delta` / `message.complete` | `{ turnId, role: "user" \| "assistant" \| "thinking", text }` |
| `tool.start` / `tool.update` / `tool.done` | `{ turnId, toolCallId, kind: "read" \| "edit" \| "execute" \| "search" \| "mcp" \| "other", title, input?, diff?, output?, exitCode?, status }` |
| `permission.request` / `permission.resolved` | `{ requestId, turnId, toolCallId?, kind, readOnly?, summary, command?, diff?, options: [{ id, label, kind }], decision? }` |
| `elicitation.request` / `elicitation.resolved` | `{ requestId, turnId, message, schema?, response? }` |
| `metrics.turn` | `{ turnId, usageMode: "delta" \| "cumulative", inputTokens, outputTokens, cachedReadTokens, reasoningTokens, contextUsed, contextLimit, costUsd?, costReported, durationMs, toolCalls, toolErrors }` |
| `config.updated` | `{ model?, mode?, options?: ConfigOption[] }` |
| `error` | `{ code?, message, needsLogin?, loginCommand? }` |

### Metrics Normalization Rules

- **Guaranteed host-measured stats:** Turn count, wall-clock duration, tool calls by kind, tool failures, and `git diff --shortstat` (`filesChanged`, `linesAdded`, `linesRemoved`) work identically for all three agents.
- **ACP-reported tokens & context %:** Each `Driver.ParseUsage` tags payloads as `delta` (e.g., `agy` `turnUsage`) or `cumulative` (`usage_update`), normalizing into per-turn records keyed by `(sessionId, turnId)`.
- **Honest cost reporting:** `costReported: true` only when the agent explicitly reports USD cost over ACP; otherwise the UI displays `"—"` / `"Plan"` alongside token counts and context fill % (never fabricated pricing tables).
- **Idempotent replay:** Keying rollups by `<sessionId>:<turnId>` ensures `session/load` history replays never double-count tokens or cost.

---

## 3. REST & SSE API Surface (`internal/web/handlers_agents.go`)

All routes sit under existing `withMiddleware` (`localhost` isolation, `dotdev_session`, `Origin`, `X-Dotdev-CSRF: 1`, `--read-only`):

| Method | Path | `--read-only` | Purpose |
|---|---|---|---|
| `GET` | `/api/agents/sessions` | Allowed | Fleet-wide sessions list (`?workspace=&agent=&status=&archived=true\|false`) + `pendingAttentionCount` |
| `GET` | `/api/agents/metrics` | Allowed | Aggregated usage & cost metrics (`?workspace=&agent=&days=7\|30\|all`) — totals + breakdown by workspace and by agent |
| `GET` | `/api/agents/stream` | Allowed | Fleet-wide SSE stream of status updates, attention alerts, and metric refreshes |
| `POST` | `/api/workspaces/{name}/agents/sessions` | Blocked (`403`) | Launch or resume session (`{ agent, title?, workdir?, prompt?, autoApprove?, resumeNativeId? }`) |
| `GET` | `/api/workspaces/{name}/agents/sessions` | Allowed | Per-workspace active + historical sessions tagged by `agent` (`opencode`, `agy`, `copilot`) |
| `GET` | `/api/workspaces/{name}/agents/discover` | Allowed | Query container ACP CLIs (`session/list`) to discover native CLI sessions (`?agent=opencode\|agy\|copilot`) and cross-reference tracked UI sessions |
| `GET` | `/api/workspaces/{name}/agents/sessions/{id}` | Allowed | Session metadata, metrics, pending approvals/elicitations, and journal events (`?afterSeq=0`) |
| `GET` | `/api/workspaces/{name}/agents/sessions/{id}/stream` | Allowed | Per-session SSE stream with `Last-Event-ID` seamless catch-up + revocation/expiry cancellation |
| `POST` | `/api/workspaces/{name}/agents/sessions/{id}/prompt` | Blocked (`403`) | Send user prompt (or `{ steer: true }` for mid-turn steering when supported) |
| `POST` | `/api/workspaces/{name}/agents/sessions/{id}/permissions/{reqId}` | Blocked (`403`) | Resolve pending permission (`{ optionId }` or `{ decision: "allow_once" \| "allow_session" \| "deny" }`) |
| `POST` | `/api/workspaces/{name}/agents/sessions/{id}/elicitations/{reqId}` | Blocked (`403`) | Submit structured clarification form (`{ action: "accept" \| "decline" \| "cancel", content? }`) |
| `POST` | `/api/workspaces/{name}/agents/sessions/{id}/cancel` | Blocked (`403`) | Send ACP `session/cancel` to stop the current turn |
| `PATCH` | `/api/workspaces/{name}/agents/sessions/{id}/config` | Blocked (`403`) | Set ACP config option (`{ configId, value }` — e.g., model or context tier) |
| `GET` | `/api/workspaces/{name}/agents/sessions/{id}/diff` | Allowed | Read-only `git status --porcelain` + capped `git diff` (256 KiB) in session's `workdir` |
| `DELETE` | `/api/workspaces/{name}/agents/sessions/{id}` | Blocked (`403`) | Stop live ACP child and archive session (`?purge=true` removes journal & index entry) |

### Security & Concurrency Guardrails

- Strict allowlist on `agent` (`opencode` | `agy` | `copilot`), `id` (`^[a-f0-9]{16}$`), and `workdir` (must clean to `/workspace` or a descendant with no `..`).
- Prompts and approvals travel strictly over JSON-RPC stdin pipes — never shell argv.
- Active process caps (max 4 live ACP processes per workspace, 12 global) and automatic shutdown cleanup when `dotdev web` receives `SIGINT`/`SIGTERM`.
- Every SSE stream subscribes to `auth.RevocationNotify()` and `auth.SessionRevocationNotify(claims.SessionID)` before re-verifying the session, and observes `claims.ExpiresAt`.

---

## 4. Frontend UI (`web/src/`)

### Navigation & Agent Tagging

- Add **Agents** (`/agents`, `/workspaces/:name/agents/:id`) to `Layout.tsx` (desktop sidebar + 5-column mobile bottom tab bar) with an amber badge when any session is `waiting_approval` or `waiting_input`.
- Distinct **AgentBadge** component tagging every session row and history item clearly by agent type:
  - `opencode` (emerald/teal badge)
  - `agy` (sky/blue badge)
  - `copilot` (violet/purple badge)
- **Workspace Detail integration (`WorkspaceDetailPage.tsx`):** Add a dedicated **Agent Sessions & History** panel directly on every workspace page showing that container's active & past sessions tagged by agent type + quick-launch buttons (`+ OpenCode`, `+ Agy`, `+ Copilot`) and per-workspace token/cost summary.

### Pages & Components

1. **`AgentsPage.tsx` (`/agents`):**
   - **Consumption & Metrics Strip:** Totals across workspaces (Tokens in/out, Reported Cost, Active/Waiting counts, Tool calls, 7d/30d/All filter, breakdown pills by agent `opencode` / `agy` / `copilot`).
   - **Attention Queue:** Pinned cards for sessions in `waiting_approval` or `waiting_input`.
   - **Workspace-Grouped Active, History & CLI Sessions:** Filterable by workspace and agent type (`All`, `OpenCode`, `Agy`, `Copilot`), with **New Agent Session** modal and a **CLI Sessions** tab to discover native terminal conversations via ACP `session/list` and take them over with 1-click **Resume in UI** (or **Open** if already tracked).
2. **`AgentSessionPage.tsx` (`/workspaces/:name/agents/:id`):**
   - **Header:** Workspace & Agent badge, semantic status pill, context window % gauge + token/cost summary pill, **Stop Turn** button (when `working`), **Archive** button.
   - **Segmented Mobile / Desktop Split:**
     - **Conversation:** Streaming Markdown/prose messages, collapsible tool cards (`Read`, `Edit` with diff, `Execute` with exit code), turn usage footer (tokens, duration, cost when reported).
     - **Sticky Approval / Elicitation Dock:** Full-width thumb-friendly **Allow Once / Allow Session / Deny** buttons or structured form inputs when waiting.
     - **Composer:** Auto-growing mobile-friendly prompt box (`Cmd/Ctrl+Enter` to send; mid-turn steer toggle when supported; hidden in `--read-only`).
     - **Changes & Metrics Drawer/Tab:** Live `git status` + unified diff viewer + per-turn usage breakdown + copyable CLI resume command (`dotdev agent <agent> -w <ws>`).
3. **Fleet Cards (`FleetPage.tsx`):** Show compact live agent count pill (`1 working`, `1 needs approval`) linking straight to that workspace's sessions.
