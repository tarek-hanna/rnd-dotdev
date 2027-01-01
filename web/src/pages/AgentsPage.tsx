import {
  Activity,
  AlertTriangle,
  Archive,
  Bot,
  ChevronRight,
  Clock,
  Coins,
  Cpu,
  History,
  Loader2,
  Plus,
  RefreshCw,
  Terminal,
  Wrench,
} from "lucide-react";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { api } from "../api/client";
import { subscribeAgentFleetStream } from "../api/sse";
import type {
  AgentKind,
  AgentMetricsSummary,
  AgentSessionDetail,
  AgentSessionSummary,
  WorkspaceSummary,
} from "../api/types";
import { AgentBadge, AgentStatusBadge } from "../components/AgentBadge";
import { DiscoveredSessionsPanel } from "../components/DiscoveredSessionsPanel";
import { LaunchAgentModal } from "../components/LaunchAgentModal";
import { useAuth } from "../context/AuthContext";
import { useRouter } from "../context/RouterContext";
import {
  AGENT_KINDS,
  AGENT_META,
  formatCost,
  formatDuration,
  formatRelativeTime,
  formatTokens,
  getContextPercentage,
  isAttentionStatus,
} from "../utils/agentFormat";

type MetricsRange = 7 | 30 | "all";
type SessionTab = "active" | "history" | "cli";

const RANGE_OPTIONS: { value: MetricsRange; label: string }[] = [
  { value: 7, label: "7d" },
  { value: 30, label: "30d" },
  { value: "all", label: "All" },
];

function parseWorkspaceParam(search: string): string {
  const params = new URLSearchParams(search);
  return params.get("workspace")?.trim() ?? "";
}

export function AgentsPage() {
  const { auth } = useAuth();
  const { search, navigate } = useRouter();

  const [workspaces, setWorkspaces] = useState<WorkspaceSummary[]>([]);
  const [activeSessions, setActiveSessions] = useState<AgentSessionSummary[]>([]);
  const [historySessions, setHistorySessions] = useState<AgentSessionSummary[]>([]);
  const [metrics, setMetrics] = useState<AgentMetricsSummary | null>(null);

  const [tab, setTab] = useState<SessionTab>("active");
  const [workspaceFilter, setWorkspaceFilter] = useState<string>(() => parseWorkspaceParam(search));
  const [cliWorkspace, setCliWorkspace] = useState<string>(() => parseWorkspaceParam(search));
  const [agentFilter, setAgentFilter] = useState<AgentKind | "">("");
  const [metricsRange, setMetricsRange] = useState<MetricsRange>(7);

  const [loading, setLoading] = useState<boolean>(true);
  const [refreshing, setRefreshing] = useState<boolean>(false);
  const [error, setError] = useState<string>("");
  const [streamStatus, setStreamStatus] = useState<"live" | "reconnecting" | "idle">("idle");
  const [launchOpen, setLaunchOpen] = useState<boolean>(false);

  const readOnly = Boolean(auth?.readOnly);
  const refreshTimerRef = useRef<number | null>(null);

  useEffect(() => {
    const param = parseWorkspaceParam(search);
    if (param) {
      setWorkspaceFilter(param);
      setCliWorkspace(param);
    }
  }, [search]);

  const isHistoryTab = tab === "history";

  const loadData = useCallback(
    async (isRefresh = false) => {
      if (isRefresh) {
        setRefreshing(true);
      } else {
        setLoading(true);
      }
      setError("");

      try {
        const wsParam = workspaceFilter || undefined;
        const agentParam = agentFilter || undefined;

        const [wsRes, activeRes, historyRes, metricsRes] = await Promise.all([
          api.listWorkspaces().catch(() => ({ workspaces: [] as WorkspaceSummary[] })),
          api.listAgentSessions({
            workspace: wsParam,
            agent: agentParam,
            archived: false,
          }),
          isHistoryTab
            ? api.listAgentSessions({
                workspace: wsParam,
                agent: agentParam,
                archived: true,
              })
            : Promise.resolve(null),
          api.getAgentMetrics({
            workspace: wsParam,
            agent: agentParam,
            days: metricsRange,
          }),
        ]);

        setWorkspaces(wsRes.workspaces ?? []);
        const activeList = (activeRes.sessions ?? []).filter((s) => s.status !== "archived");
        setActiveSessions(activeList);

        if (historyRes) {
          const archivedOnly = (historyRes.sessions ?? []).filter((s) => s.status === "archived");
          setHistorySessions(archivedOnly);
        } else {
          // If backend returned archived sessions in activeRes (e.g. unfiltered mocks), capture them too.
          const embeddedArchived = (activeRes.sessions ?? []).filter(
            (s) => s.status === "archived",
          );
          if (embeddedArchived.length > 0) {
            setHistorySessions(embeddedArchived);
          }
        }

        setMetrics(metricsRes);
      } catch (err) {
        setError(err instanceof Error ? err.message : "Failed to load agent sessions");
      } finally {
        setLoading(false);
        setRefreshing(false);
      }
    },
    [workspaceFilter, agentFilter, metricsRange, isHistoryTab],
  );

  useEffect(() => {
    void loadData(false);
  }, [loadData]);

  useEffect(() => {
    const unsubscribe = subscribeAgentFleetStream({
      onOpen: () => setStreamStatus("live"),
      onFleet: () => {
        setStreamStatus("live");
        if (refreshTimerRef.current !== null) {
          window.clearTimeout(refreshTimerRef.current);
        }
        refreshTimerRef.current = window.setTimeout(() => {
          void loadData(true);
        }, 350);
      },
      onError: (_msg, reconnecting) => {
        setStreamStatus(reconnecting ? "reconnecting" : "idle");
      },
    });

    return () => {
      unsubscribe();
      if (refreshTimerRef.current !== null) {
        window.clearTimeout(refreshTimerRef.current);
      }
    };
  }, [loadData]);

  const attentionSessions = useMemo(
    () =>
      activeSessions
        .filter((session) => isAttentionStatus(session.status))
        .sort((a, b) => b.updatedAt.localeCompare(a.updatedAt)),
    [activeSessions],
  );

  const visibleSessions = useMemo(() => {
    const source = tab === "active" ? activeSessions : historySessions;
    return source
      .filter((session) => {
        if (workspaceFilter && session.workspace !== workspaceFilter) {
          return false;
        }
        if (agentFilter && session.agent !== agentFilter) {
          return false;
        }
        return true;
      })
      .sort((a, b) => b.updatedAt.localeCompare(a.updatedAt));
  }, [tab, activeSessions, historySessions, workspaceFilter, agentFilter]);

  const groupedSessions = useMemo(() => {
    const groups = new Map<string, AgentSessionSummary[]>();
    for (const session of visibleSessions) {
      const list = groups.get(session.workspace) ?? [];
      list.push(session);
      groups.set(session.workspace, list);
    }
    return Array.from(groups.entries()).sort(([wsA], [wsB]) => wsA.localeCompare(wsB));
  }, [visibleSessions]);

  const workspaceOptions = useMemo(() => {
    const names = new Set<string>(workspaces.map((ws) => ws.name));
    for (const s of activeSessions) {
      names.add(s.workspace);
    }
    for (const s of historySessions) {
      names.add(s.workspace);
    }
    if (workspaceFilter) {
      names.add(workspaceFilter);
    }
    return Array.from(names).sort((a, b) => a.localeCompare(b));
  }, [workspaces, activeSessions, historySessions, workspaceFilter]);

  const selectedCliWorkspace = useMemo(() => {
    if (cliWorkspace && workspaceOptions.includes(cliWorkspace)) {
      return cliWorkspace;
    }
    if (workspaceFilter) {
      return workspaceFilter;
    }
    return workspaceOptions[0] ?? "";
  }, [cliWorkspace, workspaceFilter, workspaceOptions]);

  const handleCreatedSession = (session: AgentSessionDetail) => {
    setLaunchOpen(false);
    navigate(
      `/workspaces/${encodeURIComponent(session.workspace)}/agents/${encodeURIComponent(session.id)}`,
    );
  };

  return (
    <div className="space-y-6">
      {/* Page Header */}
      <div className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
        <div>
          <div className="flex items-center gap-2.5">
            <h1 className="text-2xl font-semibold tracking-tight">Agents</h1>
            {streamStatus === "live" ? (
              <span className="inline-flex items-center gap-1.5 rounded-full border border-emerald-500/30 bg-emerald-500/10 px-2 py-0.5 text-[11px] font-medium text-emerald-700 dark:text-emerald-300">
                <span className="h-1.5 w-1.5 rounded-full bg-emerald-400" />
                Live
              </span>
            ) : streamStatus === "reconnecting" ? (
              <span className="inline-flex items-center gap-1.5 rounded-full border border-amber-500/30 bg-amber-500/10 px-2 py-0.5 text-[11px] font-medium text-amber-700 dark:text-amber-300">
                <span className="h-1.5 w-1.5 animate-pulse rounded-full bg-amber-400" />
                Reconnecting…
              </span>
            ) : null}
          </div>
          <p className="mt-1 text-sm text-zinc-600 dark:text-zinc-400">
            Unified ACP control plane for OpenCode, Agy, and Copilot sessions across workspaces.
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <button
            type="button"
            onClick={() => void loadData(true)}
            disabled={refreshing}
            className="inline-flex items-center gap-1.5 rounded-xl border border-zinc-300 bg-white px-3.5 py-2 text-xs font-medium text-zinc-700 transition hover:bg-zinc-50 disabled:opacity-50 dark:border-zinc-700 dark:bg-zinc-900 dark:text-zinc-200 dark:hover:bg-zinc-800"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${refreshing ? "animate-spin" : ""}`} />
            Refresh
          </button>

          {!readOnly ? (
            <button
              type="button"
              onClick={() => setLaunchOpen(true)}
              className="inline-flex items-center gap-1.5 rounded-xl bg-sky-600 px-3.5 py-2 text-xs font-medium text-white transition hover:bg-sky-500"
            >
              <Plus className="h-3.5 w-3.5" />
              New Session
            </button>
          ) : null}
        </div>
      </div>

      {/* Metrics & Consumption Strip */}
      <section
        aria-label="Usage metrics and consumption"
        className="rounded-2xl border border-zinc-200 bg-white p-4 sm:p-5 dark:border-zinc-800 dark:bg-zinc-900/75"
      >
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2">
            <Activity className="h-4 w-4 text-sky-500" />
            <h2 className="text-sm font-semibold">Metrics &amp; Consumption</h2>
          </div>

          <fieldset
            aria-label="Metrics timeframe"
            className="inline-flex rounded-xl border border-zinc-200 bg-zinc-50 p-0.5 dark:border-zinc-800 dark:bg-zinc-950"
          >
            {RANGE_OPTIONS.map((opt) => {
              const selected = metricsRange === opt.value;
              return (
                <button
                  key={String(opt.value)}
                  type="button"
                  onClick={() => setMetricsRange(opt.value)}
                  aria-pressed={selected}
                  className={`rounded-lg px-2.5 py-1 text-xs font-medium transition ${
                    selected
                      ? "bg-white text-zinc-900 shadow-xs dark:bg-zinc-800 dark:text-zinc-100"
                      : "text-zinc-500 hover:text-zinc-800 dark:text-zinc-400 dark:hover:text-zinc-200"
                  }`}
                >
                  {opt.label}
                </button>
              );
            })}
          </fieldset>
        </div>

        <div className="mt-4 grid grid-cols-2 gap-3 lg:grid-cols-4">
          <div className="rounded-xl border border-zinc-100 bg-zinc-50/80 p-3 dark:border-zinc-800/80 dark:bg-zinc-950/60">
            <div className="flex items-center gap-1.5 text-[11px] font-medium text-zinc-500 dark:text-zinc-400">
              <Cpu className="h-3.5 w-3.5 text-sky-500" />
              Tokens (In / Out)
            </div>
            <div className="mt-1 font-mono text-base font-semibold text-zinc-900 dark:text-zinc-100">
              {metrics
                ? `${formatTokens(metrics.inputTokens)} / ${formatTokens(metrics.outputTokens)}`
                : "—"}
            </div>
            <div className="mt-0.5 text-[11px] text-zinc-500 dark:text-zinc-400">
              Cached: {metrics ? formatTokens(metrics.cachedReadTokens) : "0"}
            </div>
          </div>

          <div className="rounded-xl border border-zinc-100 bg-zinc-50/80 p-3 dark:border-zinc-800/80 dark:bg-zinc-950/60">
            <div className="flex items-center gap-1.5 text-[11px] font-medium text-zinc-500 dark:text-zinc-400">
              <Coins className="h-3.5 w-3.5 text-emerald-500" />
              Reported Cost
            </div>
            <div className="mt-1 font-mono text-base font-semibold text-zinc-900 dark:text-zinc-100">
              {metrics ? formatCost(metrics.costUsd, metrics.costReported) : "—"}
            </div>
            <div className="mt-0.5 text-[11px] text-zinc-500 dark:text-zinc-400">
              {metrics?.costReported ? "ACP-reported USD" : "Included in plan / unreported"}
            </div>
          </div>

          <div className="rounded-xl border border-zinc-100 bg-zinc-50/80 p-3 dark:border-zinc-800/80 dark:bg-zinc-950/60">
            <div className="flex items-center gap-1.5 text-[11px] font-medium text-zinc-500 dark:text-zinc-400">
              <Wrench className="h-3.5 w-3.5 text-violet-500" />
              Turns &amp; Tools
            </div>
            <div className="mt-1 font-mono text-base font-semibold text-zinc-900 dark:text-zinc-100">
              {metrics ? `${metrics.totalTurns} turns` : "—"}
            </div>
            <div className="mt-0.5 text-[11px] text-zinc-500 dark:text-zinc-400">
              {metrics
                ? `${metrics.toolCalls} tool calls${metrics.toolErrors > 0 ? ` · ${metrics.toolErrors} err` : ""}`
                : "0 tool calls"}
            </div>
          </div>

          <div className="rounded-xl border border-zinc-100 bg-zinc-50/80 p-3 dark:border-zinc-800/80 dark:bg-zinc-950/60">
            <div className="flex items-center gap-1.5 text-[11px] font-medium text-zinc-500 dark:text-zinc-400">
              <Clock className="h-3.5 w-3.5 text-amber-500" />
              Sessions &amp; Runtime
            </div>
            <div className="mt-1 font-mono text-base font-semibold text-zinc-900 dark:text-zinc-100">
              {metrics ? `${metrics.totalSessions} sessions` : "—"}
            </div>
            <div className="mt-0.5 text-[11px] text-zinc-500 dark:text-zinc-400">
              Active time: {metrics ? formatDuration(metrics.durationMs) : "0s"}
            </div>
          </div>
        </div>

        {/* Per-Agent Consumption Breakdown Pills */}
        {metrics ? (
          <div className="mt-3 flex flex-wrap gap-2 border-t border-zinc-100 pt-3 dark:border-zinc-800/80">
            {AGENT_KINDS.map((kind) => {
              const bucket = metrics.byAgent[kind];
              const totalTok = bucket ? bucket.inputTokens + bucket.outputTokens : 0;
              return (
                <div
                  key={kind}
                  className="inline-flex flex-wrap items-center gap-2 rounded-xl border border-zinc-200 bg-zinc-50/70 px-2.5 py-1.5 text-xs dark:border-zinc-800 dark:bg-zinc-950/60"
                >
                  <AgentBadge agent={kind} />
                  <span className="font-mono text-[11px] text-zinc-700 dark:text-zinc-300">
                    {bucket ? `${bucket.sessions}s · ${formatTokens(totalTok)} tok` : "0s"}
                  </span>
                  <span className="font-mono text-[11px] text-zinc-500 dark:text-zinc-400">
                    {bucket ? formatCost(bucket.costUsd, bucket.costReported) : "Plan / N/A"}
                  </span>
                </div>
              );
            })}
          </div>
        ) : null}
      </section>

      {/* Pinned Attention Queue */}
      {attentionSessions.length > 0 ? (
        <section
          aria-label="Attention queue"
          className="rounded-2xl border border-amber-500/40 bg-amber-500/10 p-4 sm:p-5 dark:border-amber-500/35 dark:bg-amber-500/10"
        >
          <div className="flex items-center justify-between gap-2">
            <div className="flex items-center gap-2 text-amber-900 dark:text-amber-200">
              <AlertTriangle className="h-4 w-4 shrink-0 text-amber-600 dark:text-amber-400" />
              <h2 className="text-sm font-semibold">
                Attention Queue ({attentionSessions.length})
              </h2>
            </div>
            <span className="text-xs text-amber-800/80 dark:text-amber-300/80">
              Waiting for approval or clarification
            </span>
          </div>

          <div className="mt-3 space-y-2">
            {attentionSessions.map((session) => (
              <div
                key={session.id}
                className="flex flex-col gap-2.5 rounded-xl border border-amber-500/30 bg-white/95 p-3 sm:flex-row sm:items-center sm:justify-between dark:border-amber-500/25 dark:bg-zinc-950/85"
              >
                <div className="min-w-0 space-y-1">
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="rounded-md bg-zinc-100 px-2 py-0.5 font-mono text-[11px] font-medium text-zinc-700 dark:bg-zinc-800 dark:text-zinc-200">
                      {session.workspace}
                    </span>
                    <AgentBadge agent={session.agent} />
                    <AgentStatusBadge status={session.status} />
                  </div>
                  <div className="truncate text-sm font-semibold text-zinc-900 dark:text-zinc-100">
                    {session.title || "Untitled session"}
                  </div>
                  <div className="text-xs text-zinc-500 dark:text-zinc-400">
                    {session.pendingApprovals > 0
                      ? `${session.pendingApprovals} pending approval(s)`
                      : null}
                    {session.pendingApprovals > 0 && session.pendingElicitations > 0 ? " · " : null}
                    {session.pendingElicitations > 0
                      ? `${session.pendingElicitations} pending question(s)`
                      : null}
                  </div>
                </div>

                <button
                  type="button"
                  onClick={() =>
                    navigate(
                      `/workspaces/${encodeURIComponent(session.workspace)}/agents/${encodeURIComponent(session.id)}`,
                    )
                  }
                  className="inline-flex shrink-0 items-center justify-center gap-1 rounded-xl bg-amber-600 px-3.5 py-2 text-xs font-semibold text-white transition hover:bg-amber-500"
                >
                  Respond
                  <ChevronRight className="h-3.5 w-3.5" />
                </button>
              </div>
            ))}
          </div>
        </section>
      ) : null}

      {/* Tabs & Filters */}
      <div className="flex flex-col gap-3 rounded-2xl border border-zinc-200 bg-white p-3.5 sm:flex-row sm:flex-wrap sm:items-center sm:justify-between dark:border-zinc-800 dark:bg-zinc-900/75">
        {/* Active / History Tabs */}
        <div
          role="tablist"
          aria-label="Session view"
          className="inline-flex rounded-xl border border-zinc-200 bg-zinc-50 p-0.5 dark:border-zinc-800 dark:bg-zinc-950"
        >
          <button
            type="button"
            role="tab"
            aria-selected={tab === "active"}
            onClick={() => setTab("active")}
            className={`inline-flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs font-medium transition ${
              tab === "active"
                ? "bg-white text-zinc-900 shadow-xs dark:bg-zinc-800 dark:text-zinc-100"
                : "text-zinc-500 hover:text-zinc-800 dark:text-zinc-400 dark:hover:text-zinc-200"
            }`}
          >
            <Bot className="h-3.5 w-3.5" />
            Active ({activeSessions.length})
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={tab === "history"}
            onClick={() => setTab("history")}
            className={`inline-flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs font-medium transition ${
              tab === "history"
                ? "bg-white text-zinc-900 shadow-xs dark:bg-zinc-800 dark:text-zinc-100"
                : "text-zinc-500 hover:text-zinc-800 dark:text-zinc-400 dark:hover:text-zinc-200"
            }`}
          >
            <History className="h-3.5 w-3.5" />
            History
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={tab === "cli"}
            onClick={() => setTab("cli")}
            className={`inline-flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs font-medium transition ${
              tab === "cli"
                ? "bg-white text-zinc-900 shadow-xs dark:bg-zinc-800 dark:text-zinc-100"
                : "text-zinc-500 hover:text-zinc-800 dark:text-zinc-400 dark:hover:text-zinc-200"
            }`}
          >
            <Terminal className="h-3.5 w-3.5" />
            CLI Sessions
          </button>
        </div>

        {/* Workspace + Agent Filters */}
        <div className="flex flex-wrap items-center gap-2">
          <select
            aria-label="Filter by workspace"
            value={workspaceFilter}
            onChange={(event) => {
              const nextWs = event.target.value;
              setWorkspaceFilter(nextWs);
              if (nextWs) {
                setCliWorkspace(nextWs);
              }
            }}
            className="rounded-xl border border-zinc-300 bg-zinc-50 px-3 py-1.5 text-xs font-medium text-zinc-800 focus:border-sky-500 focus:outline-none dark:border-zinc-700 dark:bg-zinc-950 dark:text-zinc-200"
          >
            <option value="">All Workspaces</option>
            {workspaceOptions.map((wsName) => (
              <option key={wsName} value={wsName}>
                {wsName}
              </option>
            ))}
          </select>

          <fieldset
            aria-label="Filter by agent type"
            className="inline-flex flex-wrap items-center gap-1"
          >
            <button
              type="button"
              onClick={() => setAgentFilter("")}
              aria-pressed={agentFilter === ""}
              className={`rounded-xl border px-2.5 py-1.5 text-xs font-medium transition ${
                agentFilter === ""
                  ? "border-sky-500/40 bg-sky-500/12 text-sky-700 dark:text-sky-300"
                  : "border-zinc-200 bg-zinc-50 text-zinc-600 hover:text-zinc-900 dark:border-zinc-800 dark:bg-zinc-950 dark:text-zinc-400"
              }`}
            >
              All
            </button>
            {AGENT_KINDS.map((kind) => {
              const selected = agentFilter === kind;
              const meta = AGENT_META[kind];
              return (
                <button
                  key={kind}
                  type="button"
                  onClick={() => setAgentFilter(kind)}
                  aria-pressed={selected}
                  className={`rounded-xl border px-2.5 py-1.5 text-xs font-medium transition ${
                    selected
                      ? `${meta.badgeClass} ring-1 ring-current/30`
                      : "border-zinc-200 bg-zinc-50 text-zinc-600 hover:text-zinc-900 dark:border-zinc-800 dark:bg-zinc-950 dark:text-zinc-400"
                  }`}
                >
                  {meta.label}
                </button>
              );
            })}
          </fieldset>
        </div>
      </div>

      {/* Sessions Grouped by Workspace or CLI Discovery */}
      {tab === "cli" ? (
        <section
          aria-label="CLI Sessions"
          className="space-y-4 rounded-2xl border border-zinc-200 bg-white p-4 sm:p-5 dark:border-zinc-800 dark:bg-zinc-900/75"
        >
          <div className="flex flex-col gap-2 border-b border-zinc-100 pb-3 sm:flex-row sm:items-center sm:justify-between dark:border-zinc-800">
            <div>
              <h2 className="text-sm font-semibold text-zinc-900 dark:text-zinc-100">
                Discover &amp; Resume CLI Sessions
              </h2>
              <p className="text-xs text-zinc-500 dark:text-zinc-400">
                Inspect native OpenCode, Agy, and Copilot sessions inside a workspace container.
              </p>
            </div>

            <div className="flex items-center gap-2">
              <label
                htmlFor="cli-sessions-workspace"
                className="text-xs font-medium text-zinc-600 dark:text-zinc-400"
              >
                Workspace
              </label>
              <select
                id="cli-sessions-workspace"
                aria-label="Workspace for CLI sessions"
                value={selectedCliWorkspace}
                onChange={(event) => setCliWorkspace(event.target.value)}
                disabled={workspaceOptions.length === 0}
                className="rounded-xl border border-zinc-300 bg-zinc-50 px-3 py-1.5 text-xs font-medium text-zinc-800 focus:border-sky-500 focus:outline-none disabled:opacity-50 dark:border-zinc-700 dark:bg-zinc-950 dark:text-zinc-200"
              >
                {workspaceOptions.length === 0 ? (
                  <option value="">No workspaces available</option>
                ) : (
                  workspaceOptions.map((wsName) => (
                    <option key={wsName} value={wsName}>
                      {wsName}
                    </option>
                  ))
                )}
              </select>
            </div>
          </div>

          <DiscoveredSessionsPanel
            workspace={selectedCliWorkspace}
            agentFilter={agentFilter || "all"}
            readOnly={readOnly}
          />
        </section>
      ) : loading ? (
        <div className="flex flex-col items-center justify-center rounded-2xl border border-zinc-200 bg-white py-16 dark:border-zinc-800 dark:bg-zinc-900/50">
          <Loader2 className="h-6 w-6 animate-spin text-sky-500" />
          <p className="mt-3 text-sm text-zinc-500">Loading agent sessions…</p>
        </div>
      ) : error ? (
        <div className="rounded-2xl border border-rose-500/30 bg-rose-500/10 p-5 text-sm text-rose-700 dark:text-rose-200">
          <p className="font-medium">Could not load agent sessions</p>
          <p className="mt-1 opacity-90">{error}</p>
        </div>
      ) : groupedSessions.length === 0 ? (
        <div className="rounded-2xl border border-dashed border-zinc-300 bg-white px-6 py-14 text-center dark:border-zinc-800 dark:bg-zinc-900/40">
          {tab === "history" ? (
            <Archive className="mx-auto h-8 w-8 text-zinc-400" />
          ) : (
            <Bot className="mx-auto h-8 w-8 text-zinc-400" />
          )}
          <h2 className="mt-3 text-base font-semibold">
            {tab === "history" ? "No archived sessions yet" : "No active agent sessions"}
          </h2>
          <p className="mx-auto mt-1 max-w-md text-sm text-zinc-500 dark:text-zinc-400">
            {tab === "history"
              ? "Archived agent sessions will appear here with full journals and usage metrics."
              : "Start an OpenCode, Agy, or Copilot ACP session to interact live from desktop or mobile."}
          </p>
          {!readOnly && tab === "active" ? (
            <button
              type="button"
              onClick={() => setLaunchOpen(true)}
              className="mt-4 inline-flex items-center gap-1.5 rounded-xl bg-sky-600 px-4 py-2 text-xs font-medium text-white hover:bg-sky-500"
            >
              <Plus className="h-3.5 w-3.5" />
              New Session
            </button>
          ) : null}
        </div>
      ) : (
        <div className="space-y-4">
          {groupedSessions.map(([wsName, sessions]) => {
            const wsBucket = metrics?.byWorkspace[wsName];
            return (
              <section
                key={wsName}
                className="overflow-hidden rounded-2xl border border-zinc-200 bg-white dark:border-zinc-800 dark:bg-zinc-900/75"
              >
                <div className="flex flex-wrap items-center justify-between gap-2 border-b border-zinc-100 bg-zinc-50/70 px-4 py-3 dark:border-zinc-800/80 dark:bg-zinc-950/50">
                  <div className="flex items-center gap-2">
                    <button
                      type="button"
                      onClick={() => navigate(`/workspaces/${encodeURIComponent(wsName)}`)}
                      className="text-sm font-semibold text-zinc-900 hover:text-sky-600 dark:text-zinc-100 dark:hover:text-sky-400"
                    >
                      {wsName}
                    </button>
                    <span className="rounded-full bg-zinc-200/80 px-2 py-0.5 font-mono text-[11px] text-zinc-700 dark:bg-zinc-800 dark:text-zinc-300">
                      {sessions.length}
                    </span>
                  </div>

                  {wsBucket ? (
                    <div className="flex flex-wrap items-center gap-2 font-mono text-[11px] text-zinc-500 dark:text-zinc-400">
                      <span>{formatTokens(wsBucket.inputTokens + wsBucket.outputTokens)} tok</span>
                      <span>·</span>
                      <span>{formatCost(wsBucket.costUsd, wsBucket.costReported)}</span>
                    </div>
                  ) : null}
                </div>

                <div className="divide-y divide-zinc-100 dark:divide-zinc-800/80">
                  {sessions.map((session) => {
                    const contextPct = getContextPercentage(
                      session.metrics.contextUsed,
                      session.metrics.contextLimit,
                    );
                    const totalTokens = session.metrics.inputTokens + session.metrics.outputTokens;
                    return (
                      <button
                        key={session.id}
                        type="button"
                        onClick={() =>
                          navigate(
                            `/workspaces/${encodeURIComponent(session.workspace)}/agents/${encodeURIComponent(session.id)}`,
                          )
                        }
                        className="flex w-full flex-col gap-2.5 px-4 py-3.5 text-left transition hover:bg-zinc-50 sm:flex-row sm:items-center sm:justify-between dark:hover:bg-zinc-800/50"
                      >
                        <div className="min-w-0 flex-1 space-y-1">
                          <div className="flex flex-wrap items-center gap-2">
                            <AgentBadge agent={session.agent} />
                            <AgentStatusBadge status={session.status} />
                            {session.model ? (
                              <span className="truncate rounded-md bg-zinc-100 px-1.5 py-0.5 font-mono text-[11px] text-zinc-600 dark:bg-zinc-800 dark:text-zinc-300">
                                {session.model}
                              </span>
                            ) : null}
                          </div>

                          <div className="truncate text-sm font-semibold text-zinc-900 dark:text-zinc-100">
                            {session.title || "Untitled session"}
                          </div>

                          <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1 text-xs text-zinc-500 dark:text-zinc-400">
                            <span className="truncate font-mono text-[11px]">
                              {session.workdir}
                            </span>
                            <span>·</span>
                            <span>{formatRelativeTime(session.updatedAt)}</span>
                          </div>
                        </div>

                        <div className="flex shrink-0 flex-wrap items-center gap-3 text-xs sm:justify-end">
                          <div className="space-y-0.5 text-left sm:text-right">
                            <div className="font-mono text-[11px] font-medium text-zinc-700 dark:text-zinc-200">
                              {formatTokens(totalTokens)} tok ·{" "}
                              {formatCost(session.metrics.costUsd, session.metrics.costReported)}
                            </div>
                            <div className="font-mono text-[11px] text-zinc-500 dark:text-zinc-400">
                              {session.metrics.turns} turns · {session.metrics.toolCalls} tools
                              {contextPct !== null ? ` · ${contextPct}% ctx` : ""}
                            </div>
                          </div>
                          <ChevronRight className="hidden h-4 w-4 text-zinc-400 sm:block" />
                        </div>
                      </button>
                    );
                  })}
                </div>
              </section>
            );
          })}
        </div>
      )}

      <LaunchAgentModal
        open={launchOpen}
        onClose={() => setLaunchOpen(false)}
        workspaces={workspaces}
        initialWorkspace={workspaceFilter || undefined}
        initialAgent={agentFilter || "opencode"}
        onCreated={handleCreatedSession}
      />
    </div>
  );
}
