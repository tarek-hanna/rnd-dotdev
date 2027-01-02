import {
  AlertCircle,
  AlertTriangle,
  Archive,
  ArrowLeft,
  Brain,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  Copy,
  Eye,
  FileCode2,
  FileDiff,
  GitBranch,
  HelpCircle,
  KeyRound,
  Loader2,
  MessageSquare,
  RefreshCw,
  Search,
  Send,
  Settings2,
  ShieldCheck,
  Sliders,
  Sparkles,
  Square,
  Terminal,
  Wrench,
} from "lucide-react";
import {
  type ChangeEvent,
  type FormEvent,
  type KeyboardEvent,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { api } from "../api/client";
import { subscribeAgentSessionStream } from "../api/sse";
import type {
  AgentPermissionDecision,
  AgentSessionDetail,
  AgentSessionDiffResponse,
  AgentSessionMetrics,
  AgentSessionStatus,
  ConfigOption,
  NormalizedAgentEvent,
  PendingElicitation,
  PendingPermission,
  PermissionOption,
} from "../api/types";
import { AgentBadge, AgentStatusBadge } from "../components/AgentBadge";
import { ConfirmDialog } from "../components/ConfirmDialog";
import { MarkdownContent } from "../components/MarkdownContent";
import { useAuth } from "../context/AuthContext";
import { useRouter } from "../context/RouterContext";
import { useToast } from "../context/ToastContext";
import {
  formatCost,
  formatDuration,
  formatRelativeTime,
  formatTokens,
  getContextPercentage,
} from "../utils/agentFormat";

interface AgentSessionPageProps {
  workspaceName: string;
  sessionId: string;
}

type MobilePane = "conversation" | "changes";

interface MessageTimelineItem {
  kind: "message";
  id: string;
  seq: number;
  turnId?: string;
  role: "user" | "assistant" | "thinking";
  text: string;
  timestamp: string;
  complete: boolean;
}

interface ToolTimelineItem {
  kind: "tool";
  id: string;
  seq: number;
  turnId?: string;
  toolCallId: string;
  toolKind: string;
  title: string;
  input?: string;
  diff?: string;
  output?: string;
  exitCode?: number;
  status: string;
  timestamp: string;
}

interface TurnMetricsTimelineItem {
  kind: "metrics";
  id: string;
  seq: number;
  turnId?: string;
  inputTokens: number;
  outputTokens: number;
  cachedReadTokens: number;
  costUsd: number;
  costReported: boolean;
  durationMs: number;
  toolCalls: number;
  toolErrors: number;
}

interface ErrorTimelineItem {
  kind: "error";
  id: string;
  seq: number;
  message: string;
  timestamp: string;
}

type TimelineItem =
  | MessageTimelineItem
  | ToolTimelineItem
  | TurnMetricsTimelineItem
  | ErrorTimelineItem;

function asString(value: unknown): string {
  return typeof value === "string" ? value : "";
}

function asNumber(value: unknown): number {
  return typeof value === "number" && Number.isFinite(value) ? value : 0;
}

function asBoolean(value: unknown): boolean {
  return typeof value === "boolean" ? value : false;
}

function stringifyUnknown(value: unknown): string | undefined {
  if (value === undefined || value === null) {
    return undefined;
  }
  if (typeof value === "string") {
    return value;
  }
  try {
    return JSON.stringify(value, null, 2);
  } catch {
    return String(value);
  }
}

function buildTimeline(events: NormalizedAgentEvent[]): TimelineItem[] {
  const items: TimelineItem[] = [];
  const toolIndex = new Map<string, number>();

  for (const evt of events) {
    const data = evt.data ?? {};
    const turnId = evt.turnId || asString(data.turnId) || undefined;

    if (evt.type === "message.delta" || evt.type === "message.complete") {
      const rawRole = asString(data.role);
      const role: "user" | "assistant" | "thinking" =
        rawRole === "user" || rawRole === "thinking" ? rawRole : "assistant";
      const text = asString(data.text);
      const last = items[items.length - 1];

      if (
        last &&
        last.kind === "message" &&
        last.role === role &&
        last.turnId === turnId &&
        !last.complete
      ) {
        if (evt.type === "message.delta") {
          last.text += text;
        } else {
          if (text.length > 0) {
            last.text = text;
          }
          last.complete = true;
        }
        last.timestamp = evt.timestamp;
      } else if (text.length > 0 || evt.type === "message.delta") {
        items.push({
          kind: "message",
          id: `msg-${evt.seq}`,
          seq: evt.seq,
          turnId,
          role,
          text,
          timestamp: evt.timestamp,
          complete: evt.type === "message.complete",
        });
      }
      continue;
    }

    if (evt.type === "tool.start" || evt.type === "tool.update" || evt.type === "tool.done") {
      const toolCallId = asString(data.toolCallId) || `tool-${evt.seq}`;
      const existingIdx = toolIndex.get(toolCallId);
      const nextStatus =
        asString(data.status) || (evt.type === "tool.done" ? "completed" : "running");

      if (existingIdx !== undefined) {
        const existing = items[existingIdx];
        if (existing && existing.kind === "tool") {
          const title = asString(data.title);
          if (title) {
            existing.title = title;
          }
          const toolKind = asString(data.kind);
          if (toolKind) {
            existing.toolKind = toolKind;
          }
          const input = stringifyUnknown(data.input);
          if (input) {
            existing.input = input;
          }
          const diff = asString(data.diff);
          if (diff) {
            existing.diff = diff;
          }
          const output = stringifyUnknown(data.output);
          if (output) {
            existing.output =
              existing.output && evt.type === "tool.update"
                ? `${existing.output}${output}`
                : output;
          }
          if (typeof data.exitCode === "number") {
            existing.exitCode = data.exitCode;
          }
          existing.status = nextStatus;
          existing.timestamp = evt.timestamp;
        }
      } else {
        const item: ToolTimelineItem = {
          kind: "tool",
          id: `tool-${toolCallId}-${evt.seq}`,
          seq: evt.seq,
          turnId,
          toolCallId,
          toolKind: asString(data.kind) || "other",
          title: asString(data.title) || "Tool call",
          input: stringifyUnknown(data.input),
          diff: asString(data.diff) || undefined,
          output: stringifyUnknown(data.output),
          exitCode: typeof data.exitCode === "number" ? data.exitCode : undefined,
          status: nextStatus,
          timestamp: evt.timestamp,
        };
        toolIndex.set(toolCallId, items.length);
        items.push(item);
      }
      continue;
    }

    if (evt.type === "metrics.turn") {
      items.push({
        kind: "metrics",
        id: `metrics-${evt.seq}`,
        seq: evt.seq,
        turnId,
        inputTokens: asNumber(data.inputTokens),
        outputTokens: asNumber(data.outputTokens),
        cachedReadTokens: asNumber(data.cachedReadTokens),
        costUsd: asNumber(data.costUsd),
        costReported: asBoolean(data.costReported),
        durationMs: asNumber(data.durationMs),
        toolCalls: asNumber(data.toolCalls),
        toolErrors: asNumber(data.toolErrors),
      });
      continue;
    }

    if (evt.type === "error") {
      const msg = asString(data.message) || "Agent reported an error";
      items.push({
        kind: "error",
        id: `error-${evt.seq}`,
        seq: evt.seq,
        message: msg,
        timestamp: evt.timestamp,
      });
    }
  }

  return items;
}

interface TurnMetricsSnapshot {
  turnId: string;
  inputTokens: number;
  outputTokens: number;
  cachedReadTokens: number;
  reasoningTokens: number;
  contextUsed: number;
  contextLimit: number;
  costUsd: number;
  costReported: boolean;
  durationMs: number;
  toolCalls: number;
  toolErrors: number;
}

function parseTurnMetricsSnapshot(evt: NormalizedAgentEvent): TurnMetricsSnapshot {
  const data = evt.data ?? {};
  const turnId = (evt.turnId || asString(data.turnId)).trim() || `turn-${evt.seq}`;
  return {
    turnId,
    inputTokens: asNumber(data.inputTokens),
    outputTokens: asNumber(data.outputTokens),
    cachedReadTokens: asNumber(data.cachedReadTokens),
    reasoningTokens: asNumber(data.reasoningTokens),
    contextUsed: asNumber(data.contextUsed),
    contextLimit: asNumber(data.contextLimit),
    costUsd: asNumber(data.costUsd),
    costReported: asBoolean(data.costReported),
    durationMs: asNumber(data.durationMs),
    toolCalls: asNumber(data.toolCalls),
    toolErrors: asNumber(data.toolErrors),
  };
}

function aggregateTurnMetricEvents(events: NormalizedAgentEvent[]): AgentSessionMetrics {
  const turnsById = new Map<string, TurnMetricsSnapshot>();
  let contextUsed = 0;
  let contextLimit = 0;

  for (const evt of events) {
    if (evt.type !== "metrics.turn") {
      continue;
    }
    const snap = parseTurnMetricsSnapshot(evt);
    turnsById.set(snap.turnId, snap);
    if (snap.contextUsed > 0) {
      contextUsed = snap.contextUsed;
    }
    if (snap.contextLimit > 0) {
      contextLimit = snap.contextLimit;
    }
  }

  let inputTokens = 0;
  let outputTokens = 0;
  let cachedReadTokens = 0;
  let reasoningTokens = 0;
  let costUsd = 0;
  let costReported = false;
  let durationMs = 0;
  let toolCalls = 0;
  let toolErrors = 0;

  for (const turn of turnsById.values()) {
    inputTokens += turn.inputTokens;
    outputTokens += turn.outputTokens;
    cachedReadTokens += turn.cachedReadTokens;
    reasoningTokens += turn.reasoningTokens;
    if (turn.costReported) {
      costUsd += turn.costUsd;
      costReported = true;
    }
    durationMs += turn.durationMs;
    toolCalls += turn.toolCalls;
    toolErrors += turn.toolErrors;
  }

  return {
    turns: turnsById.size,
    inputTokens,
    outputTokens,
    cachedReadTokens,
    reasoningTokens,
    contextUsed,
    contextLimit,
    costUsd,
    costReported,
    durationMs,
    toolCalls,
    toolErrors,
  };
}

function roundUsd(value: number): number {
  return value > 1e-12 ? Math.round(value * 1e10) / 1e10 : 0;
}

export function computeMetricsBaseline(
  metrics: AgentSessionMetrics,
  events: NormalizedAgentEvent[],
): AgentSessionMetrics {
  const fromEvents = aggregateTurnMetricEvents(events);
  const turns = Math.max(0, metrics.turns - fromEvents.turns);
  const costUsd = roundUsd(metrics.costUsd - fromEvents.costUsd);
  const costReported =
    metrics.costReported && (!fromEvents.costReported || costUsd > 0 || turns > 0);

  return {
    turns,
    inputTokens: Math.max(0, metrics.inputTokens - fromEvents.inputTokens),
    outputTokens: Math.max(0, metrics.outputTokens - fromEvents.outputTokens),
    cachedReadTokens: Math.max(0, metrics.cachedReadTokens - fromEvents.cachedReadTokens),
    reasoningTokens: Math.max(0, metrics.reasoningTokens - fromEvents.reasoningTokens),
    contextUsed: metrics.contextUsed,
    contextLimit: metrics.contextLimit,
    costUsd,
    costReported,
    durationMs: Math.max(0, metrics.durationMs - fromEvents.durationMs),
    toolCalls: Math.max(0, metrics.toolCalls - fromEvents.toolCalls),
    toolErrors: Math.max(0, metrics.toolErrors - fromEvents.toolErrors),
    toolCounts: metrics.toolCounts ? { ...metrics.toolCounts } : undefined,
  };
}

export function recomputeMetricsFromTurnEvents(
  baseline: AgentSessionMetrics,
  events: NormalizedAgentEvent[],
): AgentSessionMetrics {
  const fromEvents = aggregateTurnMetricEvents(events);
  return {
    ...baseline,
    turns: baseline.turns + fromEvents.turns,
    inputTokens: baseline.inputTokens + fromEvents.inputTokens,
    outputTokens: baseline.outputTokens + fromEvents.outputTokens,
    cachedReadTokens: baseline.cachedReadTokens + fromEvents.cachedReadTokens,
    reasoningTokens: baseline.reasoningTokens + fromEvents.reasoningTokens,
    contextUsed: fromEvents.contextUsed > 0 ? fromEvents.contextUsed : baseline.contextUsed,
    contextLimit: fromEvents.contextLimit > 0 ? fromEvents.contextLimit : baseline.contextLimit,
    costUsd: roundUsd(baseline.costUsd + fromEvents.costUsd),
    costReported: baseline.costReported || fromEvents.costReported,
    durationMs: baseline.durationMs + fromEvents.durationMs,
    toolCalls: baseline.toolCalls + fromEvents.toolCalls,
    toolErrors: baseline.toolErrors + fromEvents.toolErrors,
  };
}

export function applyStreamEvent(
  current: AgentSessionDetail,
  evt: NormalizedAgentEvent,
  metricsBaseline?: AgentSessionMetrics,
): AgentSessionDetail {
  if (current.events.some((item) => item.seq === evt.seq)) {
    return current;
  }
  const events = [...current.events, evt];
  const data = evt.data ?? {};

  const next: AgentSessionDetail = {
    ...current,
    events,
    updatedAt: evt.timestamp || current.updatedAt,
  };

  if (evt.type === "session.status") {
    const status = asString(data.status) as AgentSessionStatus;
    if (status) {
      next.status = status;
    }
    const reason = asString(data.reason);
    if (status === "failed" && reason) {
      next.lastError = reason;
    }
  } else if (evt.type === "permission.request") {
    const reqId = asString(data.requestId);
    if (reqId && !current.pendingPermissions.some((p) => p.requestId === reqId)) {
      const options = Array.isArray(data.options)
        ? (data.options as PermissionOption[])
        : undefined;
      const perm: PendingPermission = {
        requestId: reqId,
        turnId: evt.turnId || asString(data.turnId) || undefined,
        toolCallId: asString(data.toolCallId) || undefined,
        kind: asString(data.kind) || undefined,
        readOnly: typeof data.readOnly === "boolean" ? data.readOnly : undefined,
        summary: asString(data.summary) || "Permission requested",
        command: asString(data.command) || undefined,
        diff: asString(data.diff) || undefined,
        options,
      };
      next.pendingPermissions = [...current.pendingPermissions, perm];
      next.pendingApprovals = next.pendingPermissions.length;
      next.status = "waiting_approval";
    }
  } else if (evt.type === "permission.resolved") {
    const reqId = asString(data.requestId);
    if (reqId) {
      next.pendingPermissions = current.pendingPermissions.filter((p) => p.requestId !== reqId);
      next.pendingApprovals = next.pendingPermissions.length;
    }
  } else if (evt.type === "elicitation.request") {
    const reqId = asString(data.requestId);
    if (reqId && !current.pendingElicitations.some((e) => e.requestId === reqId)) {
      const elicit: PendingElicitation = {
        requestId: reqId,
        turnId: evt.turnId || asString(data.turnId) || undefined,
        message: asString(data.message) || "Agent requested input",
        schema:
          data.schema && typeof data.schema === "object"
            ? (data.schema as Record<string, unknown>)
            : undefined,
      };
      next.pendingElicitations = [...current.pendingElicitations, elicit];
      next.status = "waiting_input";
    }
  } else if (evt.type === "elicitation.resolved") {
    const reqId = asString(data.requestId);
    if (reqId) {
      next.pendingElicitations = current.pendingElicitations.filter((e) => e.requestId !== reqId);
    }
  } else if (evt.type === "metrics.turn") {
    const baseline = metricsBaseline ?? computeMetricsBaseline(current.metrics, current.events);
    next.metrics = {
      ...recomputeMetricsFromTurnEvents(baseline, events),
      toolCounts: current.metrics.toolCounts,
    };
  } else if (evt.type === "config.updated") {
    const model = asString(data.model);
    if (model) {
      next.model = model;
    }
    const mode = asString(data.mode);
    if (mode) {
      next.mode = mode;
    }
    if (Array.isArray(data.options)) {
      next.configOptions = data.options as ConfigOption[];
    }
  } else if (evt.type === "error") {
    const msg = asString(data.message);
    if (msg) {
      next.lastError = msg;
    }
    if (typeof data.needsLogin === "boolean") {
      next.needsLogin = data.needsLogin;
    }
    const loginCmd = asString(data.loginCommand);
    if (loginCmd) {
      next.loginCommand = loginCmd;
    }
  }

  return next;
}

function getToolKindVisual(kind: string): { label: string; icon: typeof Wrench } {
  switch (kind.toLowerCase()) {
    case "read":
      return { label: "Read", icon: FileCode2 };
    case "edit":
      return { label: "Edit", icon: FileDiff };
    case "execute":
      return { label: "Execute", icon: Terminal };
    case "search":
      return { label: "Search", icon: Search };
    case "mcp":
      return { label: "MCP", icon: Sliders };
    default:
      return { label: kind ? kind.toUpperCase() : "Tool", icon: Wrench };
  }
}

function DiffLines({ diff }: { diff: string }) {
  const lines = diff.split("\n");
  return (
    <pre className="max-h-72 overflow-auto rounded-lg border border-zinc-200 bg-zinc-950 p-2.5 font-mono text-[11px] leading-relaxed text-zinc-200 dark:border-zinc-800">
      {lines.map((line, index) => {
        let colorClass = "text-zinc-300";
        if (line.startsWith("+") && !line.startsWith("+++")) {
          colorClass = "bg-emerald-500/15 text-emerald-300";
        } else if (line.startsWith("-") && !line.startsWith("---")) {
          colorClass = "bg-rose-500/15 text-rose-300";
        } else if (line.startsWith("@@")) {
          colorClass = "text-sky-400";
        } else if (
          line.startsWith("diff --git") ||
          line.startsWith("+++") ||
          line.startsWith("---")
        ) {
          colorClass = "font-semibold text-zinc-400";
        }
        return (
          <div key={`${index}-${line.slice(0, 24)}`} className={`px-1 ${colorClass}`}>
            {line || " "}
          </div>
        );
      })}
    </pre>
  );
}

function ToolCallCard({ item }: { item: ToolTimelineItem }) {
  const [expanded, setExpanded] = useState<boolean>(false);
  const { label, icon: Icon } = getToolKindVisual(item.toolKind);
  const isRunning = item.status === "running" || item.status === "pending";
  const isFailed =
    item.status === "failed" ||
    item.status === "error" ||
    (item.exitCode !== undefined && item.exitCode !== 0);
  const hasDetails = Boolean(item.input || item.diff || item.output);

  return (
    <div className="rounded-xl border border-zinc-200 bg-white dark:border-zinc-800 dark:bg-zinc-900/75">
      <button
        type="button"
        onClick={() => hasDetails && setExpanded((prev) => !prev)}
        disabled={!hasDetails}
        className="flex w-full items-center justify-between gap-2 px-3 py-2.5 text-left text-xs disabled:cursor-default"
      >
        <div className="flex min-w-0 items-center gap-2">
          {hasDetails ? (
            expanded ? (
              <ChevronDown className="h-3.5 w-3.5 shrink-0 text-zinc-400" />
            ) : (
              <ChevronRight className="h-3.5 w-3.5 shrink-0 text-zinc-400" />
            )
          ) : (
            <span className="w-3.5 shrink-0" />
          )}
          <span className="inline-flex shrink-0 items-center gap-1 rounded-md border border-zinc-200 bg-zinc-100 px-1.5 py-0.5 font-mono text-[10px] font-semibold text-zinc-700 dark:border-zinc-700 dark:bg-zinc-800 dark:text-zinc-300">
            <Icon className="h-3 w-3" />
            {label}
          </span>
          <span className="truncate font-mono text-xs font-medium text-zinc-800 dark:text-zinc-200">
            {item.title}
          </span>
        </div>

        <div className="flex shrink-0 items-center gap-2">
          {item.exitCode !== undefined ? (
            <span
              className={`rounded px-1.5 py-0.5 font-mono text-[10px] font-semibold ${
                item.exitCode === 0
                  ? "bg-emerald-500/15 text-emerald-700 dark:text-emerald-300"
                  : "bg-rose-500/15 text-rose-700 dark:text-rose-300"
              }`}
            >
              exit {item.exitCode}
            </span>
          ) : null}
          {isRunning ? (
            <Loader2 className="h-3.5 w-3.5 animate-spin text-sky-500" />
          ) : isFailed ? (
            <AlertCircle className="h-3.5 w-3.5 text-rose-500" />
          ) : (
            <CheckCircle2 className="h-3.5 w-3.5 text-emerald-500" />
          )}
        </div>
      </button>

      {expanded && hasDetails ? (
        <div className="space-y-2.5 border-t border-zinc-100 px-3 py-2.5 dark:border-zinc-800">
          {item.input ? (
            <div>
              <div className="mb-1 text-[10px] font-semibold tracking-wider text-zinc-400 uppercase">
                Input
              </div>
              <pre className="max-h-40 overflow-auto rounded-lg bg-zinc-50 p-2 font-mono text-[11px] text-zinc-800 dark:bg-zinc-950 dark:text-zinc-200">
                {item.input}
              </pre>
            </div>
          ) : null}
          {item.diff ? (
            <div>
              <div className="mb-1 text-[10px] font-semibold tracking-wider text-zinc-400 uppercase">
                Diff
              </div>
              <DiffLines diff={item.diff} />
            </div>
          ) : null}
          {item.output ? (
            <div>
              <div className="mb-1 text-[10px] font-semibold tracking-wider text-zinc-400 uppercase">
                Output
              </div>
              <pre className="max-h-56 overflow-auto rounded-lg bg-zinc-950 p-2.5 font-mono text-[11px] whitespace-pre-wrap text-zinc-200">
                {item.output}
              </pre>
            </div>
          ) : null}
        </div>
      ) : null}
    </div>
  );
}

const UNKNOWN_MODEL_ERROR_RE = /unknown model|model not found/i;

function getComposerConfigRank(opt: ConfigOption): number {
  if (opt.category === "model" || opt.id === "model") {
    return 0;
  }
  if (opt.category === "thought_level" || opt.id === "thought_level") {
    return 1;
  }
  if (opt.category === "mode" || opt.id === "mode") {
    return 2;
  }
  return -1;
}

function getComposerConfigOptions(options: ConfigOption[]): ConfigOption[] {
  return options
    .filter((opt) => getComposerConfigRank(opt) >= 0)
    .sort((a, b) => getComposerConfigRank(a) - getComposerConfigRank(b));
}

function ConfigOptionSelect({
  opt,
  selectId,
  disabled,
  compact = false,
  onChange,
}: {
  opt: ConfigOption;
  selectId: string;
  disabled: boolean;
  compact?: boolean;
  onChange: (value: string) => void;
}) {
  const currentVal = opt.currentValue ?? opt.value ?? "";
  const choices = opt.options ?? [];
  const label = opt.label || opt.name || opt.id;
  const isUnknownCurrent =
    currentVal.length > 0 && choices.length > 0 && !choices.some((c) => c.value === currentVal);

  const toneClass = isUnknownCurrent
    ? "border-amber-500/70 bg-amber-500/10 text-amber-900 dark:text-amber-200"
    : "border-zinc-300 bg-zinc-50 text-zinc-900 dark:border-zinc-700 dark:bg-zinc-950 dark:text-zinc-100";

  return (
    <select
      id={selectId}
      value={currentVal}
      disabled={disabled}
      onChange={(event) => onChange(event.target.value)}
      className={`${
        compact
          ? "max-w-[240px] rounded-lg border px-2 py-1 text-[11px]"
          : "mt-1 w-full rounded-xl border px-2.5 py-1.5 text-xs"
      } focus:border-sky-500 focus:outline-none disabled:opacity-60 ${toneClass}`}
    >
      {isUnknownCurrent ? (
        <option value={currentVal} disabled>
          Unknown ({currentVal}) — select a valid option
        </option>
      ) : currentVal === "" && choices.length > 0 ? (
        <option value="" disabled>
          Select {label}…
        </option>
      ) : null}
      {choices.map((choice) => (
        <option key={choice.value} value={choice.value}>
          {choice.label || choice.name || choice.value}
        </option>
      ))}
    </select>
  );
}

function ThinkingBubble({ item }: { item: MessageTimelineItem }) {
  const [open, setOpen] = useState<boolean>(false);
  return (
    <div className="rounded-xl border border-zinc-200/80 bg-zinc-100/60 dark:border-zinc-800 dark:bg-zinc-900/50">
      <button
        type="button"
        onClick={() => setOpen((prev) => !prev)}
        className="flex w-full items-center justify-between gap-2 px-3 py-2 text-left text-xs text-zinc-600 dark:text-zinc-400"
      >
        <span className="flex items-center gap-1.5 font-medium">
          <Brain className="h-3.5 w-3.5 text-violet-500" />
          Thinking
        </span>
        {open ? <ChevronDown className="h-3.5 w-3.5" /> : <ChevronRight className="h-3.5 w-3.5" />}
      </button>
      {open ? (
        <div className="border-t border-zinc-200/70 px-3 py-2.5 text-xs leading-relaxed text-zinc-600 dark:border-zinc-800 dark:text-zinc-400">
          <MarkdownContent text={item.text} compact />
        </div>
      ) : null}
    </div>
  );
}

interface SchemaProperty {
  type?: string;
  title?: string;
  description?: string;
  enum?: string[];
  default?: unknown;
}

function ElicitationFormCard({
  elicitation,
  readOnly,
  busy,
  onSubmit,
}: {
  elicitation: PendingElicitation;
  readOnly: boolean;
  busy: boolean;
  onSubmit: (
    requestId: string,
    action: "accept" | "decline" | "cancel",
    content?: Record<string, unknown>,
  ) => void;
}) {
  const properties = useMemo(() => {
    const raw = elicitation.schema?.properties;
    if (raw && typeof raw === "object" && !Array.isArray(raw)) {
      return Object.entries(raw as Record<string, SchemaProperty>);
    }
    return [];
  }, [elicitation.schema]);

  const requiredSet = useMemo(() => {
    const raw = elicitation.schema?.required;
    return new Set(Array.isArray(raw) ? raw.filter((v): v is string => typeof v === "string") : []);
  }, [elicitation.schema]);

  const [values, setValues] = useState<Record<string, string | boolean>>(() => {
    const initial: Record<string, string | boolean> = {};
    for (const [key, prop] of properties) {
      if (prop.type === "boolean") {
        initial[key] = typeof prop.default === "boolean" ? prop.default : false;
      } else if (prop.enum && prop.enum.length > 0) {
        initial[key] = typeof prop.default === "string" ? prop.default : prop.enum[0];
      } else {
        initial[key] = prop.default !== undefined ? String(prop.default) : "";
      }
    }
    return initial;
  });
  const [freeText, setFreeText] = useState<string>("");

  const handleAccept = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (properties.length === 0) {
      onSubmit(elicitation.requestId, "accept", { response: freeText });
      return;
    }
    const content: Record<string, unknown> = {};
    for (const [key, prop] of properties) {
      const val = values[key];
      if (prop.type === "number" || prop.type === "integer") {
        const parsed = Number(val);
        content[key] = Number.isNaN(parsed) ? val : parsed;
      } else {
        content[key] = val;
      }
    }
    onSubmit(elicitation.requestId, "accept", content);
  };

  return (
    <form
      onSubmit={handleAccept}
      className="rounded-xl border border-amber-500/40 bg-white p-3.5 shadow-sm dark:border-amber-500/35 dark:bg-zinc-900"
    >
      <div className="flex items-start gap-2">
        <HelpCircle className="mt-0.5 h-4 w-4 shrink-0 text-amber-500" />
        <div className="min-w-0 flex-1">
          <div className="text-xs font-semibold text-amber-900 dark:text-amber-200">
            Clarification Requested
          </div>
          <p className="mt-0.5 text-xs leading-relaxed text-zinc-700 dark:text-zinc-300">
            {elicitation.message}
          </p>
        </div>
      </div>

      {readOnly ? (
        <div className="mt-3 flex items-center gap-1.5 rounded-lg bg-amber-500/10 px-2.5 py-2 text-xs text-amber-800 dark:text-amber-200">
          <Eye className="h-3.5 w-3.5 shrink-0" />
          Input required — responses are disabled in read-only mode.
        </div>
      ) : (
        <>
          <div className="mt-3 space-y-2.5">
            {properties.length > 0 ? (
              properties.map(([key, prop]) => {
                const inputId = `elicit-${elicitation.requestId}-${key}`;
                const labelText = prop.title || key;
                const isReq = requiredSet.has(key);

                if (prop.type === "boolean") {
                  return (
                    <label
                      key={key}
                      htmlFor={inputId}
                      className="flex items-center gap-2 text-xs text-zinc-700 dark:text-zinc-300"
                    >
                      <input
                        id={inputId}
                        type="checkbox"
                        checked={Boolean(values[key])}
                        onChange={(e) =>
                          setValues((prev) => ({ ...prev, [key]: e.target.checked }))
                        }
                        disabled={busy}
                        className="h-4 w-4 rounded border-zinc-300 text-sky-600"
                      />
                      <span className="font-medium">{labelText}</span>
                      {prop.description ? (
                        <span className="text-zinc-500">({prop.description})</span>
                      ) : null}
                    </label>
                  );
                }

                if (prop.enum && prop.enum.length > 0) {
                  return (
                    <div key={key}>
                      <label
                        htmlFor={inputId}
                        className="block text-xs font-medium text-zinc-700 dark:text-zinc-300"
                      >
                        {labelText}
                        {isReq ? <span className="text-rose-500"> *</span> : null}
                      </label>
                      <select
                        id={inputId}
                        value={String(values[key] ?? "")}
                        onChange={(e) => setValues((prev) => ({ ...prev, [key]: e.target.value }))}
                        disabled={busy}
                        className="mt-1 w-full rounded-xl border border-zinc-300 bg-zinc-50 px-3 py-2 text-xs text-zinc-900 focus:border-sky-500 focus:outline-none dark:border-zinc-700 dark:bg-zinc-950 dark:text-zinc-100"
                      >
                        {prop.enum.map((option) => (
                          <option key={option} value={option}>
                            {option}
                          </option>
                        ))}
                      </select>
                      {prop.description ? (
                        <p className="mt-0.5 text-[11px] text-zinc-500">{prop.description}</p>
                      ) : null}
                    </div>
                  );
                }

                return (
                  <div key={key}>
                    <label
                      htmlFor={inputId}
                      className="block text-xs font-medium text-zinc-700 dark:text-zinc-300"
                    >
                      {labelText}
                      {isReq ? <span className="text-rose-500"> *</span> : null}
                    </label>
                    <input
                      id={inputId}
                      type={prop.type === "number" || prop.type === "integer" ? "number" : "text"}
                      required={isReq}
                      value={String(values[key] ?? "")}
                      onChange={(e) => setValues((prev) => ({ ...prev, [key]: e.target.value }))}
                      disabled={busy}
                      placeholder={prop.description || `Enter ${labelText}…`}
                      className="mt-1 w-full rounded-xl border border-zinc-300 bg-zinc-50 px-3 py-2 text-xs text-zinc-900 focus:border-sky-500 focus:outline-none dark:border-zinc-700 dark:bg-zinc-950 dark:text-zinc-100"
                    />
                  </div>
                );
              })
            ) : (
              <div>
                <label htmlFor={`elicit-free-${elicitation.requestId}`} className="sr-only">
                  Response
                </label>
                <input
                  id={`elicit-free-${elicitation.requestId}`}
                  type="text"
                  value={freeText}
                  onChange={(e) => setFreeText(e.target.value)}
                  disabled={busy}
                  placeholder="Type your response…"
                  className="w-full rounded-xl border border-zinc-300 bg-zinc-50 px-3 py-2 text-xs text-zinc-900 focus:border-sky-500 focus:outline-none dark:border-zinc-700 dark:bg-zinc-950 dark:text-zinc-100"
                />
              </div>
            )}
          </div>

          <div className="mt-3 grid grid-cols-3 gap-2">
            <button
              type="submit"
              disabled={busy}
              className="min-h-[40px] rounded-xl bg-emerald-600 px-3 py-2 text-xs font-semibold text-white transition hover:bg-emerald-500 disabled:opacity-50"
            >
              Submit
            </button>
            <button
              type="button"
              disabled={busy}
              onClick={() => onSubmit(elicitation.requestId, "decline")}
              className="min-h-[40px] rounded-xl border border-zinc-300 bg-white px-3 py-2 text-xs font-semibold text-zinc-700 transition hover:bg-zinc-50 disabled:opacity-50 dark:border-zinc-700 dark:bg-zinc-800 dark:text-zinc-200"
            >
              Decline
            </button>
            <button
              type="button"
              disabled={busy}
              onClick={() => onSubmit(elicitation.requestId, "cancel")}
              className="min-h-[40px] rounded-xl border border-rose-500/35 bg-rose-500/10 px-3 py-2 text-xs font-semibold text-rose-600 transition hover:bg-rose-500/20 disabled:opacity-50 dark:text-rose-300"
            >
              Cancel
            </button>
          </div>
        </>
      )}
    </form>
  );
}

function getPermissionOptionStyle(kind?: string): string {
  const normalized = (kind ?? "").toLowerCase();
  if (normalized.includes("reject") || normalized.includes("deny")) {
    return "border border-rose-500/40 bg-rose-500/10 text-rose-700 hover:bg-rose-500/20 dark:text-rose-300";
  }
  if (normalized.includes("always") || normalized.includes("session")) {
    return "bg-sky-600 text-white hover:bg-sky-500";
  }
  return "bg-emerald-600 text-white hover:bg-emerald-500";
}

export function AgentSessionPage({ workspaceName, sessionId }: AgentSessionPageProps) {
  const { auth } = useAuth();
  const { navigate } = useRouter();
  const { pushToast } = useToast();

  const [detail, setDetail] = useState<AgentSessionDetail | null>(null);
  const [diff, setDiff] = useState<AgentSessionDiffResponse | null>(null);
  const [loading, setLoading] = useState<boolean>(true);
  const [loadingDiff, setLoadingDiff] = useState<boolean>(false);
  const [error, setError] = useState<string>("");
  const [streamBanner, setStreamBanner] = useState<string>("");
  const [streamConnected, setStreamConnected] = useState<boolean>(false);

  const [mobilePane, setMobilePane] = useState<MobilePane>("conversation");
  const [promptText, setPromptText] = useState<string>("");
  const [sendingPrompt, setSendingPrompt] = useState<boolean>(false);
  const [cancellingTurn, setCancellingTurn] = useState<boolean>(false);
  const [resolvingId, setResolvingId] = useState<string | null>(null);
  const [updatingConfigId, setUpdatingConfigId] = useState<string | null>(null);
  const [confirmArchive, setConfirmArchive] = useState<boolean>(false);
  const [archiving, setArchiving] = useState<boolean>(false);

  const textareaRef = useRef<HTMLTextAreaElement | null>(null);
  const timelineEndRef = useRef<HTMLDivElement | null>(null);
  const lastSeqRef = useRef<number>(0);
  const metricsBaselineRef = useRef<AgentSessionMetrics | null>(null);

  const readOnly = Boolean(auth?.readOnly);

  const loadDiff = useCallback(async () => {
    setLoadingDiff(true);
    try {
      const data = await api.getAgentSessionDiff(workspaceName, sessionId);
      setDiff(data);
    } catch {
      // Diff may be unavailable when workspace is stopped or workdir isn't a git repo.
    } finally {
      setLoadingDiff(false);
    }
  }, [workspaceName, sessionId]);

  const loadSession = useCallback(async () => {
    setError("");
    try {
      const data = await api.getAgentSession(workspaceName, sessionId, 0);
      metricsBaselineRef.current = computeMetricsBaseline(data.metrics, data.events);
      setDetail(data);
      const maxSeq = data.events.reduce((acc, item) => Math.max(acc, item.seq), 0);
      lastSeqRef.current = maxSeq;
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to load agent session");
    } finally {
      setLoading(false);
    }
  }, [workspaceName, sessionId]);

  useEffect(() => {
    setLoading(true);
    setDetail(null);
    setDiff(null);
    metricsBaselineRef.current = null;
    void loadSession();
    void loadDiff();
  }, [loadSession, loadDiff]);

  const shouldStream = !loading && detail !== null && detail.status !== "archived";

  useEffect(() => {
    if (!shouldStream) {
      return;
    }

    const unsubscribe = subscribeAgentSessionStream(
      workspaceName,
      sessionId,
      {
        onOpen: () => {
          setStreamConnected(true);
          setStreamBanner("");
        },
        onEvent: (evt) => {
          lastSeqRef.current = Math.max(lastSeqRef.current, evt.seq);
          setStreamConnected(true);
          setStreamBanner("");
          setDetail((current) =>
            current
              ? applyStreamEvent(current, evt, metricsBaselineRef.current ?? undefined)
              : current,
          );

          if (evt.type === "tool.done") {
            const toolKind = asString(evt.data?.kind).toLowerCase();
            if (toolKind === "edit" || toolKind === "execute") {
              void loadDiff();
            }
          }
        },
        onError: (message, reconnecting) => {
          setStreamConnected(false);
          setStreamBanner(reconnecting ? message : "");
        },
      },
      lastSeqRef.current,
    );

    return unsubscribe;
  }, [shouldStream, workspaceName, sessionId, loadDiff]);

  const timeline = useMemo(() => buildTimeline(detail?.events ?? []), [detail?.events]);

  useEffect(() => {
    if (timeline.length > 0 && timelineEndRef.current) {
      timelineEndRef.current.scrollIntoView({ behavior: "smooth", block: "end" });
    }
  }, [timeline.length]);

  const resizeTextarea = (element: HTMLTextAreaElement) => {
    element.style.height = "auto";
    element.style.height = `${Math.min(element.scrollHeight, 160)}px`;
  };

  const handlePromptChange = (event: ChangeEvent<HTMLTextAreaElement>) => {
    setPromptText(event.target.value);
    resizeTextarea(event.target);
  };

  const submitPrompt = async (steer = false) => {
    const trimmed = promptText.trim();
    if (!trimmed || sendingPrompt || readOnly) {
      return;
    }
    setSendingPrompt(true);
    try {
      await api.sendAgentPrompt(workspaceName, sessionId, {
        prompt: trimmed,
        steer: steer || undefined,
      });
      setPromptText("");
      if (textareaRef.current) {
        textareaRef.current.style.height = "auto";
      }
      if (steer) {
        pushToast("Sent steering instruction", "info");
      }
    } catch (err) {
      pushToast(err instanceof Error ? err.message : "Failed to send prompt", "error");
    } finally {
      setSendingPrompt(false);
    }
  };

  const handlePromptKeyDown = (event: KeyboardEvent<HTMLTextAreaElement>) => {
    if (event.nativeEvent.isComposing || event.keyCode === 229) {
      return;
    }

    const canSteerNow = Boolean(detail?.supportsSteering && detail.status === "working");
    const isWorkingNow = detail?.status === "working";

    if ((event.metaKey || event.ctrlKey) && event.key === "Enter") {
      event.preventDefault();
      if (!isWorkingNow || canSteerNow) {
        void submitPrompt(canSteerNow);
      }
      return;
    }

    if (
      event.key === "Enter" &&
      !event.shiftKey &&
      !event.altKey &&
      !event.metaKey &&
      !event.ctrlKey
    ) {
      const isTouchDevice =
        typeof window !== "undefined" &&
        typeof window.matchMedia === "function" &&
        window.matchMedia("(pointer: coarse)").matches;
      if (isTouchDevice) {
        return;
      }
      event.preventDefault();
      if (!isWorkingNow || canSteerNow) {
        void submitPrompt(canSteerNow);
      }
    }
  };

  const handleCancelTurn = async () => {
    setCancellingTurn(true);
    try {
      await api.cancelAgentTurn(workspaceName, sessionId);
      pushToast("Requested turn cancellation", "info");
    } catch (err) {
      pushToast(err instanceof Error ? err.message : "Failed to cancel turn", "error");
    } finally {
      setCancellingTurn(false);
    }
  };

  const handleResolvePermission = async (
    requestId: string,
    payload: { optionId?: string; decision?: AgentPermissionDecision },
  ) => {
    setResolvingId(requestId);
    try {
      await api.resolveAgentPermission(workspaceName, sessionId, requestId, payload);
      setDetail((current) =>
        current
          ? {
              ...current,
              pendingPermissions: current.pendingPermissions.filter(
                (p) => p.requestId !== requestId,
              ),
              pendingApprovals: Math.max(0, current.pendingApprovals - 1),
            }
          : current,
      );
      pushToast("Approval response sent", "success");
    } catch (err) {
      pushToast(err instanceof Error ? err.message : "Failed to send approval", "error");
    } finally {
      setResolvingId(null);
    }
  };

  const handleResolveElicitation = async (
    requestId: string,
    action: "accept" | "decline" | "cancel",
    content?: Record<string, unknown>,
  ) => {
    setResolvingId(requestId);
    try {
      await api.resolveAgentElicitation(workspaceName, sessionId, requestId, {
        action,
        content,
      });
      setDetail((current) =>
        current
          ? {
              ...current,
              pendingElicitations: current.pendingElicitations.filter(
                (e) => e.requestId !== requestId,
              ),
            }
          : current,
      );
      pushToast("Clarification submitted", "success");
    } catch (err) {
      pushToast(err instanceof Error ? err.message : "Failed to submit clarification", "error");
    } finally {
      setResolvingId(null);
    }
  };

  const handleConfigChange = async (configId: string, value: string) => {
    setUpdatingConfigId(configId);
    try {
      const updated = await api.updateAgentConfig(workspaceName, sessionId, {
        configId,
        value,
      });
      setDetail((current) =>
        current
          ? {
              ...current,
              status: updated.status,
              lastError: updated.lastError,
              needsLogin: updated.needsLogin,
              loginCommand: updated.loginCommand,
              model: updated.model,
              mode: updated.mode,
              configOptions: updated.configOptions,
            }
          : updated,
      );
      pushToast("Updated session configuration", "success");
    } catch (err) {
      pushToast(err instanceof Error ? err.message : "Failed to update config", "error");
    } finally {
      setUpdatingConfigId(null);
    }
  };

  const handleArchiveSession = async () => {
    setArchiving(true);
    try {
      await api.deleteAgentSession(workspaceName, sessionId, false);
      pushToast("Session archived", "success");
      setConfirmArchive(false);
      navigate("/agents");
    } catch (err) {
      pushToast(err instanceof Error ? err.message : "Failed to archive session", "error");
    } finally {
      setArchiving(false);
    }
  };

  const handleCopyText = async (value: string, label: string) => {
    try {
      await navigator.clipboard.writeText(value);
      pushToast(`${label} copied`, "success");
    } catch {
      pushToast(`Could not copy ${label}`, "error");
    }
  };

  if (loading) {
    return (
      <div className="flex flex-col items-center justify-center py-20">
        <Loader2 className="h-6 w-6 animate-spin text-sky-500" />
        <p className="mt-3 text-sm text-zinc-500">Loading agent session…</p>
      </div>
    );
  }

  if (error || !detail) {
    return (
      <div className="space-y-4">
        <button
          type="button"
          onClick={() => navigate("/agents")}
          className="inline-flex items-center gap-1.5 text-sm font-medium text-zinc-600 hover:text-zinc-900 dark:text-zinc-400 dark:hover:text-zinc-100"
        >
          <ArrowLeft className="h-4 w-4" />
          Back to Agents
        </button>
        <div className="rounded-2xl border border-rose-500/30 bg-rose-500/10 p-5 text-sm text-rose-700 dark:text-rose-200">
          {error || "Agent session not found."}
        </div>
      </div>
    );
  }

  const contextPct = getContextPercentage(detail.metrics.contextUsed, detail.metrics.contextLimit);
  const totalTokens = detail.metrics.inputTokens + detail.metrics.outputTokens;
  const isWorking = detail.status === "working";
  const isArchived = detail.status === "archived";
  const canSteer = Boolean(detail.supportsSteering && isWorking);
  const hasPendingDock =
    detail.pendingPermissions.length > 0 || detail.pendingElicitations.length > 0;
  const resumeCommand =
    detail.resumeCommand ||
    (detail.workspace
      ? `dotdev agent -w ${detail.workspace} ${detail.agent}`
      : `dotdev agent ${detail.agent}`);
  const toolCountEntries = Object.entries(detail.metrics.toolCounts ?? {}).sort(
    ([, a], [, b]) => b - a,
  );
  const composerConfigOptions = getComposerConfigOptions(detail.configOptions);

  return (
    <div className="space-y-4">
      {/* Responsive Session Header */}
      <div className="space-y-3 rounded-2xl border border-zinc-200 bg-white p-4 dark:border-zinc-800 dark:bg-zinc-900/75">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex flex-wrap items-center gap-2 text-xs">
            <button
              type="button"
              onClick={() => navigate("/agents")}
              className="inline-flex items-center gap-1 font-medium text-zinc-600 hover:text-zinc-900 dark:text-zinc-400 dark:hover:text-zinc-100"
            >
              <ArrowLeft className="h-3.5 w-3.5" />
              Agents
            </button>
            <span className="text-zinc-300 dark:text-zinc-700">/</span>
            <button
              type="button"
              onClick={() => navigate(`/workspaces/${encodeURIComponent(detail.workspace)}`)}
              className="rounded-md bg-zinc-100 px-2 py-0.5 font-mono font-medium text-zinc-700 hover:text-sky-600 dark:bg-zinc-800 dark:text-zinc-300 dark:hover:text-sky-400"
            >
              {detail.workspace}
            </button>
            {streamConnected && !isArchived ? (
              <span className="inline-flex items-center gap-1 rounded-full bg-emerald-500/10 px-2 py-0.5 text-[10px] font-medium text-emerald-700 dark:text-emerald-300">
                <span className="h-1.5 w-1.5 rounded-full bg-emerald-400" />
                Live
              </span>
            ) : null}
          </div>

          <div className="flex flex-wrap items-center gap-2">
            {!readOnly && isWorking ? (
              <button
                type="button"
                disabled={cancellingTurn}
                onClick={() => void handleCancelTurn()}
                className="inline-flex items-center gap-1.5 rounded-xl border border-rose-500/35 bg-rose-500/10 px-3 py-1.5 text-xs font-medium text-rose-600 transition hover:bg-rose-500/20 disabled:opacity-50 dark:text-rose-300"
              >
                {cancellingTurn ? (
                  <Loader2 className="h-3.5 w-3.5 animate-spin" />
                ) : (
                  <Square className="h-3.5 w-3.5" />
                )}
                Stop Turn
              </button>
            ) : null}

            {!readOnly && !isArchived ? (
              <button
                type="button"
                onClick={() => setConfirmArchive(true)}
                className="inline-flex items-center gap-1.5 rounded-xl border border-zinc-300 bg-white px-3 py-1.5 text-xs font-medium text-zinc-700 transition hover:border-rose-500/40 hover:text-rose-600 dark:border-zinc-700 dark:bg-zinc-900 dark:text-zinc-200"
              >
                <Archive className="h-3.5 w-3.5" />
                Archive
              </button>
            ) : null}
          </div>
        </div>

        <div className="flex flex-col gap-3 lg:flex-row lg:items-center lg:justify-between">
          <div className="min-w-0">
            <div className="flex flex-wrap items-center gap-2">
              <h1 className="truncate text-lg font-semibold tracking-tight sm:text-xl">
                {detail.title || "Untitled session"}
              </h1>
              <AgentBadge agent={detail.agent} size="md" />
              <AgentStatusBadge status={detail.status} size="md" />
            </div>
            <div className="mt-1 flex flex-wrap items-center gap-2 font-mono text-[11px] text-zinc-500 dark:text-zinc-400">
              <span>{detail.workdir}</span>
              {detail.model ? (
                <>
                  <span>·</span>
                  <span>{detail.model}</span>
                </>
              ) : null}
              <span>·</span>
              <span>Updated {formatRelativeTime(detail.updatedAt)}</span>
            </div>
          </div>

          {/* Context Gauge & Token/Cost Summary Pill */}
          <div className="flex flex-wrap items-center gap-2.5">
            {contextPct !== null ? (
              <div className="flex items-center gap-2 rounded-xl border border-zinc-200 bg-zinc-50 px-3 py-1.5 dark:border-zinc-800 dark:bg-zinc-950/70">
                <span className="text-[11px] font-medium text-zinc-500 dark:text-zinc-400">
                  Ctx
                </span>
                <div className="h-2 w-20 overflow-hidden rounded-full bg-zinc-200 dark:bg-zinc-800">
                  <div
                    className={`h-full rounded-full transition-all ${
                      contextPct >= 90
                        ? "bg-rose-500"
                        : contextPct >= 70
                          ? "bg-amber-500"
                          : "bg-emerald-500"
                    }`}
                    style={{ width: `${contextPct}%` }}
                  />
                </div>
                <span className="font-mono text-[11px] font-semibold text-zinc-800 dark:text-zinc-200">
                  {contextPct}%
                </span>
              </div>
            ) : null}

            <div className="rounded-xl border border-zinc-200 bg-zinc-50 px-3 py-1.5 font-mono text-[11px] text-zinc-700 dark:border-zinc-800 dark:bg-zinc-950/70 dark:text-zinc-300">
              {formatTokens(totalTokens)} tok ·{" "}
              {formatCost(detail.metrics.costUsd, detail.metrics.costReported)}
            </div>
          </div>
        </div>
      </div>

      {/* Actionable Login Banner */}
      {detail.needsLogin ? (
        <div className="rounded-2xl border border-amber-500/40 bg-amber-500/10 p-4 text-xs text-amber-900 dark:text-amber-200">
          <div className="flex items-start gap-2.5">
            <KeyRound className="mt-0.5 h-4 w-4 shrink-0 text-amber-600 dark:text-amber-400" />
            <div className="min-w-0 flex-1 space-y-2">
              <div className="font-semibold">Agent login required</div>
              <p className="opacity-90">
                Authenticate this agent inside the workspace sandbox, then start a new turn.
              </p>
              {detail.loginCommand ? (
                <div className="flex items-center justify-between gap-2 rounded-xl border border-amber-500/30 bg-white/90 px-3 py-2 font-mono text-xs text-zinc-900 dark:bg-zinc-950/80 dark:text-zinc-100">
                  <code className="truncate">{detail.loginCommand}</code>
                  <button
                    type="button"
                    onClick={() => void handleCopyText(detail.loginCommand ?? "", "Login command")}
                    aria-label="Copy login command"
                    className="shrink-0 rounded-lg p-1 text-zinc-500 hover:bg-zinc-100 hover:text-zinc-900 dark:hover:bg-zinc-800 dark:hover:text-zinc-100"
                  >
                    <Copy className="h-3.5 w-3.5" />
                  </button>
                </div>
              ) : null}
            </div>
          </div>
        </div>
      ) : detail.lastError ? (
        <div className="flex items-start gap-2 rounded-2xl border border-rose-500/35 bg-rose-500/10 p-3.5 text-xs text-rose-700 dark:text-rose-200">
          <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" />
          <div className="min-w-0 flex-1 space-y-1">
            <div>{detail.lastError}</div>
            {UNKNOWN_MODEL_ERROR_RE.test(detail.lastError) ? (
              <p className="font-medium text-amber-800 dark:text-amber-300">
                Pick a supported model in the selector below and resend your prompt.
              </p>
            ) : null}
          </div>
        </div>
      ) : null}

      {streamBanner ? (
        <div className="rounded-xl border border-amber-500/30 bg-amber-500/10 px-3 py-2 text-xs text-amber-800 dark:text-amber-200">
          {streamBanner}
        </div>
      ) : null}

      {/* Mobile Segmented Toggle */}
      <div className="lg:hidden">
        <div
          role="tablist"
          aria-label="Session view panes"
          className="grid grid-cols-2 rounded-xl border border-zinc-200 bg-white p-1 dark:border-zinc-800 dark:bg-zinc-900"
        >
          <button
            type="button"
            role="tab"
            aria-selected={mobilePane === "conversation"}
            onClick={() => setMobilePane("conversation")}
            className={`inline-flex items-center justify-center gap-1.5 rounded-lg py-2 text-xs font-medium transition ${
              mobilePane === "conversation"
                ? "bg-sky-500/12 text-sky-700 dark:text-sky-300"
                : "text-zinc-600 dark:text-zinc-400"
            }`}
          >
            <MessageSquare className="h-3.5 w-3.5" />
            Conversation
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={mobilePane === "changes"}
            onClick={() => setMobilePane("changes")}
            className={`inline-flex items-center justify-center gap-1.5 rounded-lg py-2 text-xs font-medium transition ${
              mobilePane === "changes"
                ? "bg-sky-500/12 text-sky-700 dark:text-sky-300"
                : "text-zinc-600 dark:text-zinc-400"
            }`}
          >
            <GitBranch className="h-3.5 w-3.5" />
            Changes &amp; Stats
            {diff && diff.filesChanged > 0 ? (
              <span className="rounded-full bg-sky-500/20 px-1.5 py-0.5 font-mono text-[10px]">
                {diff.filesChanged}
              </span>
            ) : null}
          </button>
        </div>
      </div>

      {/* Responsive Split Layout */}
      <div className="grid grid-cols-1 gap-4 lg:grid-cols-[minmax(0,1fr)_360px] lg:items-start">
        {/* Conversation Pane */}
        <section
          aria-label="Conversation"
          className={`flex flex-col rounded-2xl border border-zinc-200 bg-white dark:border-zinc-800 dark:bg-zinc-900/75 ${
            mobilePane === "conversation" ? "flex" : "hidden lg:flex"
          }`}
        >
          {/* Timeline */}
          <div className="min-h-[340px] max-h-[65vh] space-y-3 overflow-y-auto p-4">
            {timeline.length === 0 ? (
              <div className="flex flex-col items-center justify-center py-14 text-center">
                <Sparkles className="h-7 w-7 text-zinc-400" />
                <p className="mt-2.5 text-sm font-medium text-zinc-700 dark:text-zinc-300">
                  Session ready
                </p>
                <p className="mt-1 max-w-sm text-xs text-zinc-500 dark:text-zinc-400">
                  Send a prompt below to start collaborating with this agent inside{" "}
                  <code className="font-mono">{detail.workdir}</code>.
                </p>
              </div>
            ) : (
              timeline.map((item) => {
                if (item.kind === "message") {
                  if (item.role === "thinking") {
                    return <ThinkingBubble key={item.id} item={item} />;
                  }
                  const isUser = item.role === "user";
                  return (
                    <div
                      key={item.id}
                      className={`flex ${isUser ? "justify-end" : "justify-start"}`}
                    >
                      <div
                        className={`max-w-[90%] rounded-2xl px-3.5 py-2.5 text-sm leading-relaxed sm:max-w-[82%] ${
                          isUser
                            ? "whitespace-pre-wrap break-words bg-sky-600 text-white"
                            : "min-w-0 border border-zinc-200 bg-zinc-50 text-zinc-900 dark:border-zinc-800 dark:bg-zinc-950/75 dark:text-zinc-100"
                        }`}
                      >
                        {isUser ? item.text : <MarkdownContent text={item.text} />}
                        {!item.complete && !isUser ? (
                          <span className="ml-1 inline-block h-3.5 w-1.5 animate-pulse rounded-xs bg-sky-500 align-middle" />
                        ) : null}
                      </div>
                    </div>
                  );
                }

                if (item.kind === "tool") {
                  return <ToolCallCard key={item.id} item={item} />;
                }

                if (item.kind === "metrics") {
                  return (
                    <div
                      key={item.id}
                      className="flex flex-wrap items-center gap-x-2.5 gap-y-1 px-1 font-mono text-[11px] text-zinc-500 dark:text-zinc-400"
                    >
                      <span>
                        Turn: {formatTokens(item.inputTokens)} in /{" "}
                        {formatTokens(item.outputTokens)} out
                      </span>
                      {item.cachedReadTokens > 0 ? (
                        <span>({formatTokens(item.cachedReadTokens)} cached)</span>
                      ) : null}
                      <span>·</span>
                      <span>{formatDuration(item.durationMs)}</span>
                      {item.toolCalls > 0 ? (
                        <>
                          <span>·</span>
                          <span>{item.toolCalls} tools</span>
                        </>
                      ) : null}
                      <span>·</span>
                      <span>{formatCost(item.costUsd, item.costReported)}</span>
                    </div>
                  );
                }

                return (
                  <div
                    key={item.id}
                    className="flex items-start gap-2 rounded-xl border border-rose-500/30 bg-rose-500/10 px-3 py-2 text-xs text-rose-700 dark:text-rose-200"
                  >
                    <AlertCircle className="mt-0.5 h-3.5 w-3.5 shrink-0" />
                    <div className="min-w-0 flex-1 space-y-1">
                      <div>{item.message}</div>
                      {UNKNOWN_MODEL_ERROR_RE.test(item.message) ? (
                        <p className="font-medium text-amber-800 dark:text-amber-300">
                          Pick a supported model in the selector below and resend your prompt.
                        </p>
                      ) : null}
                    </div>
                  </div>
                );
              })
            )}
            <div ref={timelineEndRef} />
          </div>

          {/* Sticky Approval & Elicitation Dock */}
          {hasPendingDock ? (
            <div className="sticky bottom-0 space-y-2.5 border-t border-amber-500/35 bg-amber-500/10 p-3.5 backdrop-blur-xs">
              {detail.pendingPermissions.map((perm) => {
                const busy = resolvingId === perm.requestId;
                const customOptions = perm.options ?? [];

                return (
                  <div
                    key={perm.requestId}
                    className="rounded-xl border border-amber-500/40 bg-white p-3.5 shadow-sm dark:border-amber-500/35 dark:bg-zinc-900"
                  >
                    <div className="flex items-start gap-2">
                      <ShieldCheck className="mt-0.5 h-4 w-4 shrink-0 text-amber-500" />
                      <div className="min-w-0 flex-1 space-y-1.5">
                        <div className="flex flex-wrap items-center gap-1.5">
                          <span className="text-xs font-semibold text-amber-900 dark:text-amber-200">
                            Approval Needed
                          </span>
                          {perm.kind ? (
                            <span className="rounded bg-zinc-100 px-1.5 py-0.5 font-mono text-[10px] uppercase text-zinc-600 dark:bg-zinc-800 dark:text-zinc-300">
                              {perm.kind}
                            </span>
                          ) : null}
                        </div>
                        <p className="text-xs text-zinc-800 dark:text-zinc-200">{perm.summary}</p>
                        {perm.command ? (
                          <pre className="overflow-x-auto rounded-lg bg-zinc-950 px-2.5 py-1.5 font-mono text-[11px] text-zinc-200">
                            {perm.command}
                          </pre>
                        ) : null}
                        {perm.diff ? <DiffLines diff={perm.diff} /> : null}
                      </div>
                    </div>

                    {readOnly ? (
                      <div className="mt-3 flex items-center gap-1.5 rounded-lg bg-amber-500/10 px-2.5 py-2 text-xs text-amber-800 dark:text-amber-200">
                        <Eye className="h-3.5 w-3.5 shrink-0" />
                        Approval required — actions are disabled in read-only mode.
                      </div>
                    ) : customOptions.length > 0 ? (
                      <div className="mt-3 grid grid-cols-1 gap-2 sm:grid-cols-3">
                        {customOptions.map((opt) => (
                          <button
                            key={opt.id}
                            type="button"
                            disabled={busy}
                            onClick={() =>
                              void handleResolvePermission(perm.requestId, { optionId: opt.id })
                            }
                            className={`min-h-[42px] rounded-xl px-3 py-2 text-xs font-semibold transition disabled:opacity-50 ${getPermissionOptionStyle(opt.kind)}`}
                          >
                            {opt.label}
                          </button>
                        ))}
                      </div>
                    ) : (
                      <div className="mt-3 grid grid-cols-3 gap-2">
                        <button
                          type="button"
                          disabled={busy}
                          onClick={() =>
                            void handleResolvePermission(perm.requestId, {
                              decision: "allow_once",
                            })
                          }
                          className="min-h-[42px] rounded-xl bg-emerald-600 px-3 py-2 text-xs font-semibold text-white transition hover:bg-emerald-500 disabled:opacity-50"
                        >
                          Allow Once
                        </button>
                        <button
                          type="button"
                          disabled={busy}
                          onClick={() =>
                            void handleResolvePermission(perm.requestId, {
                              decision: "allow_session",
                            })
                          }
                          className="min-h-[42px] rounded-xl bg-sky-600 px-3 py-2 text-xs font-semibold text-white transition hover:bg-sky-500 disabled:opacity-50"
                        >
                          Allow Session
                        </button>
                        <button
                          type="button"
                          disabled={busy}
                          onClick={() =>
                            void handleResolvePermission(perm.requestId, { decision: "deny" })
                          }
                          className="min-h-[42px] rounded-xl border border-rose-500/40 bg-rose-500/10 px-3 py-2 text-xs font-semibold text-rose-600 transition hover:bg-rose-500/20 disabled:opacity-50 dark:text-rose-300"
                        >
                          Deny
                        </button>
                      </div>
                    )}
                  </div>
                );
              })}

              {detail.pendingElicitations.map((elicit) => (
                <ElicitationFormCard
                  key={elicit.requestId}
                  elicitation={elicit}
                  readOnly={readOnly}
                  busy={resolvingId === elicit.requestId}
                  onSubmit={(reqId, action, content) =>
                    void handleResolveElicitation(reqId, action, content)
                  }
                />
              ))}
            </div>
          ) : null}

          {/* Composer */}
          {!readOnly && !isArchived ? (
            <form
              onSubmit={(event) => {
                event.preventDefault();
                void submitPrompt(canSteer);
              }}
              className="border-t border-zinc-200 p-3 dark:border-zinc-800"
            >
              {composerConfigOptions.length > 0 ? (
                <div
                  aria-label="Session quick settings"
                  className="mb-2.5 flex flex-wrap items-center gap-x-3 gap-y-2 border-b border-zinc-100 pb-2.5 dark:border-zinc-800/80"
                >
                  {composerConfigOptions.map((opt) => {
                    const selectId = `composer-config-${opt.id}`;
                    const label = opt.label || opt.name || opt.id;
                    return (
                      <div key={opt.id} className="flex items-center gap-1.5">
                        <label
                          htmlFor={selectId}
                          className="text-[11px] font-medium text-zinc-500 dark:text-zinc-400"
                        >
                          {label}
                        </label>
                        <ConfigOptionSelect
                          opt={opt}
                          selectId={selectId}
                          compact
                          disabled={updatingConfigId === opt.id}
                          onChange={(value) => void handleConfigChange(opt.id, value)}
                        />
                      </div>
                    );
                  })}
                </div>
              ) : null}

              <div className="flex items-end gap-2">
                <textarea
                  ref={textareaRef}
                  rows={1}
                  aria-label="Prompt message"
                  value={promptText}
                  onChange={handlePromptChange}
                  onKeyDown={handlePromptKeyDown}
                  disabled={sendingPrompt || (isWorking && !canSteer)}
                  placeholder={
                    canSteer
                      ? "Steer active turn… (Enter to send, Shift+Enter for new line)"
                      : isWorking
                        ? "Agent is working… Stop Turn to interrupt"
                        : "Message agent… (Enter to send, Shift+Enter for new line)"
                  }
                  className="max-h-40 min-h-[42px] flex-1 resize-none overflow-y-auto rounded-xl border border-zinc-300 bg-zinc-50 px-3.5 py-2.5 text-sm text-zinc-900 placeholder:text-zinc-400 focus:border-sky-500 focus:outline-none disabled:opacity-60 dark:border-zinc-700 dark:bg-zinc-950 dark:text-zinc-100"
                />

                {canSteer ? (
                  <button
                    type="submit"
                    disabled={sendingPrompt || promptText.trim().length === 0}
                    className="inline-flex min-h-[42px] shrink-0 items-center gap-1.5 rounded-xl bg-amber-600 px-3.5 py-2 text-xs font-semibold text-white transition hover:bg-amber-500 disabled:opacity-50"
                  >
                    {sendingPrompt ? (
                      <Loader2 className="h-4 w-4 animate-spin" />
                    ) : (
                      <Send className="h-4 w-4" />
                    )}
                    Steer
                  </button>
                ) : (
                  <button
                    type="submit"
                    disabled={sendingPrompt || isWorking || promptText.trim().length === 0}
                    aria-label="Send prompt"
                    className="inline-flex min-h-[42px] shrink-0 items-center gap-1.5 rounded-xl bg-sky-600 px-3.5 py-2 text-xs font-semibold text-white transition hover:bg-sky-500 disabled:opacity-50"
                  >
                    {sendingPrompt ? (
                      <Loader2 className="h-4 w-4 animate-spin" />
                    ) : (
                      <Send className="h-4 w-4" />
                    )}
                    Send
                  </button>
                )}
              </div>
            </form>
          ) : readOnly ? (
            <div className="flex items-center gap-2 border-t border-zinc-200 bg-zinc-50 px-4 py-3 text-xs text-zinc-500 dark:border-zinc-800 dark:bg-zinc-950/60 dark:text-zinc-400">
              <Eye className="h-3.5 w-3.5 shrink-0" />
              Read-only mode is active — sending prompts is disabled.
            </div>
          ) : (
            <div className="flex items-center gap-2 border-t border-zinc-200 bg-zinc-50 px-4 py-3 text-xs text-zinc-500 dark:border-zinc-800 dark:bg-zinc-950/60 dark:text-zinc-400">
              <Archive className="h-3.5 w-3.5 shrink-0" />
              This session is archived. Launch a new session to continue working.
            </div>
          )}
        </section>

        {/* Changes & Stats Sidebar / Mobile Tab */}
        <aside
          aria-label="Changes and statistics"
          className={`space-y-4 ${mobilePane === "changes" ? "block" : "hidden lg:block"}`}
        >
          {/* Git Status & Diff Viewer */}
          <section className="rounded-2xl border border-zinc-200 bg-white p-4 dark:border-zinc-800 dark:bg-zinc-900/75">
            <div className="flex items-center justify-between gap-2">
              <div className="flex items-center gap-2">
                <GitBranch className="h-4 w-4 text-sky-500" />
                <h2 className="text-sm font-semibold">Workspace Changes</h2>
              </div>
              <button
                type="button"
                onClick={() => void loadDiff()}
                disabled={loadingDiff}
                aria-label="Refresh git diff"
                className="inline-flex items-center gap-1 rounded-lg border border-zinc-200 px-2 py-1 text-[11px] font-medium text-zinc-600 hover:bg-zinc-50 disabled:opacity-50 dark:border-zinc-700 dark:text-zinc-300 dark:hover:bg-zinc-800"
              >
                <RefreshCw className={`h-3 w-3 ${loadingDiff ? "animate-spin" : ""}`} />
                Refresh
              </button>
            </div>

            {diff ? (
              <div className="mt-3 space-y-2.5">
                <div className="flex flex-wrap items-center gap-2 font-mono text-[11px]">
                  <span className="rounded-md bg-zinc-100 px-2 py-0.5 text-zinc-700 dark:bg-zinc-800 dark:text-zinc-300">
                    {diff.filesChanged} file{diff.filesChanged === 1 ? "" : "s"}
                  </span>
                  <span className="rounded-md bg-emerald-500/10 px-2 py-0.5 text-emerald-700 dark:text-emerald-300">
                    +{diff.linesAdded}
                  </span>
                  <span className="rounded-md bg-rose-500/10 px-2 py-0.5 text-rose-700 dark:text-rose-300">
                    -{diff.linesRemoved}
                  </span>
                </div>

                {diff.status.trim().length > 0 ? (
                  <pre className="max-h-32 overflow-auto rounded-lg border border-zinc-200 bg-zinc-50 p-2 font-mono text-[11px] text-zinc-800 dark:border-zinc-800 dark:bg-zinc-950 dark:text-zinc-300">
                    {diff.status}
                  </pre>
                ) : (
                  <p className="text-xs text-zinc-500 dark:text-zinc-400">Working tree clean.</p>
                )}

                {diff.diff.trim().length > 0 ? <DiffLines diff={diff.diff} /> : null}

                {diff.truncated ? (
                  <p className="text-[11px] text-amber-600 dark:text-amber-400">
                    Diff output truncated to 256 KiB.
                  </p>
                ) : null}
              </div>
            ) : (
              <p className="mt-3 text-xs text-zinc-500 dark:text-zinc-400">
                {loadingDiff ? "Checking git status…" : "No git diff available."}
              </p>
            )}
          </section>

          {/* Config Options */}
          {detail.configOptions.length > 0 ? (
            <section className="rounded-2xl border border-zinc-200 bg-white p-4 dark:border-zinc-800 dark:bg-zinc-900/75">
              <div className="flex items-center gap-2">
                <Settings2 className="h-4 w-4 text-sky-500" />
                <h2 className="text-sm font-semibold">Session Configuration</h2>
              </div>
              <div className="mt-3 space-y-3">
                {detail.configOptions.map((opt) => {
                  const selectId = `config-${opt.id}`;
                  return (
                    <div key={opt.id}>
                      <label
                        htmlFor={selectId}
                        className="block text-xs font-medium text-zinc-700 dark:text-zinc-300"
                      >
                        {opt.label || opt.name || opt.id}
                      </label>
                      <ConfigOptionSelect
                        opt={opt}
                        selectId={selectId}
                        disabled={readOnly || isArchived || updatingConfigId === opt.id}
                        onChange={(value) => void handleConfigChange(opt.id, value)}
                      />
                      {opt.description ? (
                        <p className="mt-0.5 text-[11px] text-zinc-500 dark:text-zinc-400">
                          {opt.description}
                        </p>
                      ) : null}
                    </div>
                  );
                })}
              </div>
            </section>
          ) : null}

          {/* Token & Tool Breakdown */}
          <section className="rounded-2xl border border-zinc-200 bg-white p-4 dark:border-zinc-800 dark:bg-zinc-900/75">
            <div className="flex items-center gap-2">
              <Wrench className="h-4 w-4 text-sky-500" />
              <h2 className="text-sm font-semibold">Session Usage</h2>
            </div>

            <dl className="mt-3 grid grid-cols-2 gap-2 text-xs">
              <div className="rounded-xl bg-zinc-50 p-2.5 dark:bg-zinc-950/60">
                <dt className="text-[11px] text-zinc-500 dark:text-zinc-400">Input Tokens</dt>
                <dd className="mt-0.5 font-mono font-semibold">
                  {formatTokens(detail.metrics.inputTokens)}
                </dd>
              </div>
              <div className="rounded-xl bg-zinc-50 p-2.5 dark:bg-zinc-950/60">
                <dt className="text-[11px] text-zinc-500 dark:text-zinc-400">Output Tokens</dt>
                <dd className="mt-0.5 font-mono font-semibold">
                  {formatTokens(detail.metrics.outputTokens)}
                </dd>
              </div>
              <div className="rounded-xl bg-zinc-50 p-2.5 dark:bg-zinc-950/60">
                <dt className="text-[11px] text-zinc-500 dark:text-zinc-400">Cached Read</dt>
                <dd className="mt-0.5 font-mono font-semibold">
                  {formatTokens(detail.metrics.cachedReadTokens)}
                </dd>
              </div>
              <div className="rounded-xl bg-zinc-50 p-2.5 dark:bg-zinc-950/60">
                <dt className="text-[11px] text-zinc-500 dark:text-zinc-400">Reported Cost</dt>
                <dd className="mt-0.5 font-mono font-semibold">
                  {formatCost(detail.metrics.costUsd, detail.metrics.costReported)}
                </dd>
              </div>
              <div className="rounded-xl bg-zinc-50 p-2.5 dark:bg-zinc-950/60">
                <dt className="text-[11px] text-zinc-500 dark:text-zinc-400">Turns / Duration</dt>
                <dd className="mt-0.5 font-mono font-semibold">
                  {detail.metrics.turns} · {formatDuration(detail.metrics.durationMs)}
                </dd>
              </div>
              <div className="rounded-xl bg-zinc-50 p-2.5 dark:bg-zinc-950/60">
                <dt className="text-[11px] text-zinc-500 dark:text-zinc-400">Tool Calls</dt>
                <dd className="mt-0.5 font-mono font-semibold">
                  {detail.metrics.toolCalls}
                  {detail.metrics.toolErrors > 0 ? ` (${detail.metrics.toolErrors} err)` : ""}
                </dd>
              </div>
            </dl>

            {toolCountEntries.length > 0 ? (
              <div className="mt-3 flex flex-wrap gap-1.5 border-t border-zinc-100 pt-3 dark:border-zinc-800">
                {toolCountEntries.map(([kind, count]) => (
                  <span
                    key={kind}
                    className="rounded-md bg-zinc-100 px-2 py-0.5 font-mono text-[11px] text-zinc-700 dark:bg-zinc-800 dark:text-zinc-300"
                  >
                    {kind}: {count}
                  </span>
                ))}
              </div>
            ) : null}
          </section>

          {/* CLI Resume Command */}
          <section className="rounded-2xl border border-zinc-200 bg-white p-4 dark:border-zinc-800 dark:bg-zinc-900/75">
            <div className="flex items-center gap-2">
              <Terminal className="h-4 w-4 text-sky-500" />
              <h2 className="text-sm font-semibold">CLI Resume Handoff</h2>
            </div>
            <p className="mt-1 text-xs text-zinc-500 dark:text-zinc-400">
              Continue this session locally from your terminal:
            </p>
            <div className="mt-2 flex items-center justify-between gap-2 rounded-xl border border-zinc-200 bg-zinc-50 px-3 py-2 dark:border-zinc-800 dark:bg-zinc-950/70">
              <code className="truncate font-mono text-[11px] text-zinc-800 dark:text-zinc-200">
                {resumeCommand}
              </code>
              <button
                type="button"
                onClick={() => void handleCopyText(resumeCommand, "Resume command")}
                aria-label="Copy CLI resume command"
                className="shrink-0 rounded-lg p-1 text-zinc-500 hover:bg-zinc-200/70 hover:text-zinc-900 dark:hover:bg-zinc-800 dark:hover:text-zinc-100"
              >
                <Copy className="h-3.5 w-3.5" />
              </button>
            </div>
          </section>
        </aside>
      </div>

      <ConfirmDialog
        open={confirmArchive}
        title="Archive agent session?"
        description="This stops the live ACP process and moves the session to history. Its event journal and metrics will remain readable."
        confirmLabel="Archive"
        tone="danger"
        busy={archiving}
        onConfirm={() => void handleArchiveSession()}
        onCancel={() => setConfirmArchive(false)}
      />
    </div>
  );
}
