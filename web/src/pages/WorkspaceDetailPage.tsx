import {
  ArrowLeft,
  Bot,
  ChevronRight,
  Code,
  Copy,
  ExternalLink,
  Globe,
  Hammer,
  HardDrive,
  KeyRound,
  Loader2,
  Network,
  Package,
  Play,
  Plus,
  RefreshCw,
  RotateCw,
  ScrollText,
  Shield,
  Square,
  Terminal,
  Trash2,
} from "lucide-react";
import { type FormEvent, useCallback, useEffect, useState } from "react";
import { api } from "../api/client";
import type {
  AgentKind,
  AgentMetricsSummary,
  AgentSessionDetail,
  AgentSessionSummary,
  EditorTarget,
  WorkspaceAction,
  WorkspaceDetail,
} from "../api/types";
import { ActionOutputModal } from "../components/ActionOutputModal";
import { AgentBadge, AgentStatusBadge } from "../components/AgentBadge";
import { DiscoveredSessionsPanel } from "../components/DiscoveredSessionsPanel";
import { LaunchAgentModal } from "../components/LaunchAgentModal";
import { StatusBadge } from "../components/StatusBadge";
import { useAuth } from "../context/AuthContext";
import { useRouter } from "../context/RouterContext";
import { useToast } from "../context/ToastContext";
import { useClientCapabilities } from "../hooks/useClientCapabilities";
import {
  AGENT_KINDS,
  AGENT_META,
  formatCost,
  formatRelativeTime,
  formatTokens,
} from "../utils/agentFormat";

interface WorkspaceDetailPageProps {
  workspaceName: string;
}

function isRunningStatus(status: string): boolean {
  const normalized = status.trim().toLowerCase();
  return normalized === "running" || normalized === "ready";
}

export function WorkspaceDetailPage({ workspaceName }: WorkspaceDetailPageProps) {
  const { auth } = useAuth();
  const { navigate } = useRouter();
  const { pushToast } = useToast();
  const capabilities = useClientCapabilities(Boolean(auth?.hostCapabilities.editors));

  const [detail, setDetail] = useState<WorkspaceDetail | null>(null);
  const [loading, setLoading] = useState<boolean>(true);
  const [error, setError] = useState<string>("");
  const [busyAction, setBusyAction] = useState<boolean>(false);

  const [portInput, setPortInput] = useState<string>("");
  const [exposingPorts, setExposingPorts] = useState<boolean>(false);
  const [stoppingPort, setStoppingPort] = useState<number | "all" | null>(null);

  const [streamAction, setStreamAction] = useState<WorkspaceAction | null>(null);
  const [agentSessions, setAgentSessions] = useState<AgentSessionSummary[]>([]);
  const [agentMetrics, setAgentMetrics] = useState<AgentMetricsSummary | null>(null);
  const [agentSectionTab, setAgentSectionTab] = useState<"mission_control" | "cli_sessions">(
    "mission_control",
  );
  const [launchAgentModal, setLaunchAgentModal] = useState<{
    open: boolean;
    agent: AgentKind;
  }>({ open: false, agent: "opencode" });

  const readOnly = Boolean(auth?.readOnly);

  const loadWorkspace = useCallback(async () => {
    setError("");
    try {
      const [data, sessionsRes, metricsRes] = await Promise.all([
        api.getWorkspace(workspaceName),
        api
          .listWorkspaceAgentSessions(workspaceName)
          .catch(() => ({ sessions: [] as AgentSessionSummary[], pendingAttentionCount: 0 })),
        api.getAgentMetrics({ workspace: workspaceName, days: 30 }).catch(() => null),
      ]);
      setDetail(data);
      setAgentSessions(sessionsRes.sessions ?? []);
      setAgentMetrics(metricsRes);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to load workspace details");
    } finally {
      setLoading(false);
    }
  }, [workspaceName]);

  useEffect(() => {
    setLoading(true);
    void loadWorkspace();
  }, [loadWorkspace]);

  const handleQuickAction = async (action: "stop" | "restart") => {
    setBusyAction(true);
    try {
      const res = await api.runWorkspaceAction(workspaceName, action);
      pushToast(res.message || `${action} complete`, "success");
      await loadWorkspace();
    } catch (err) {
      pushToast(err instanceof Error ? err.message : `Failed to ${action}`, "error");
    } finally {
      setBusyAction(false);
    }
  };

  const handleLaunchEditor = async (target: EditorTarget) => {
    setBusyAction(true);
    try {
      const res = await api.openWorkspaceEditor(workspaceName, target);
      pushToast(res.message || `Launched ${target}`, "success");
    } catch (err) {
      pushToast(err instanceof Error ? err.message : `Failed to launch ${target}`, "error");
    } finally {
      setBusyAction(false);
    }
  };

  const handleExposePorts = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    const specs = portInput
      .split(/[\s,]+/)
      .map((item) => item.trim())
      .filter((item) => item.length > 0);
    if (specs.length === 0) {
      return;
    }

    setExposingPorts(true);
    try {
      const res = await api.exposeWorkspacePorts(workspaceName, specs);
      setDetail((current) => (current ? { ...current, ports: res.ports } : current));
      setPortInput("");
      pushToast(`Exposed port(s): ${specs.join(", ")}`, "success");
    } catch (err) {
      pushToast(err instanceof Error ? err.message : "Failed to expose port(s)", "error");
    } finally {
      setExposingPorts(false);
    }
  };

  const handleStopPort = async (port: number | "all") => {
    setStoppingPort(port);
    try {
      await api.stopWorkspacePort(workspaceName, port);
      const updated = await api.listWorkspacePorts(workspaceName);
      setDetail((current) => (current ? { ...current, ports: updated.ports } : current));
      pushToast(
        port === "all" ? "Stopped all port forwards" : `Stopped forward on port ${port}`,
        "success",
      );
    } catch (err) {
      pushToast(err instanceof Error ? err.message : "Failed to stop port forward", "error");
    } finally {
      setStoppingPort(null);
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
        <p className="mt-3 text-sm text-zinc-500">Loading workspace…</p>
      </div>
    );
  }

  if (error || !detail) {
    return (
      <div className="space-y-4">
        <button
          type="button"
          onClick={() => navigate("/")}
          className="inline-flex items-center gap-1.5 text-sm font-medium text-zinc-600 hover:text-zinc-900 dark:text-zinc-400 dark:hover:text-zinc-100"
        >
          <ArrowLeft className="h-4 w-4" />
          Back to Fleet
        </button>
        <div className="rounded-2xl border border-rose-500/30 bg-rose-500/10 p-5 text-sm text-rose-700 dark:text-rose-200">
          {error || "Workspace not found."}
        </div>
      </div>
    );
  }

  const running = isRunningStatus(detail.status);

  return (
    <div className="space-y-6">
      {/* Back Nav & Title */}
      <div className="space-y-3">
        <button
          type="button"
          onClick={() => navigate("/")}
          className="inline-flex items-center gap-1.5 text-xs font-medium text-zinc-600 hover:text-zinc-900 dark:text-zinc-400 dark:hover:text-zinc-100"
        >
          <ArrowLeft className="h-3.5 w-3.5" />
          Back to Fleet
        </button>

        <div className="flex flex-col gap-4 lg:flex-row lg:items-start lg:justify-between">
          <div>
            <div className="flex flex-wrap items-center gap-2.5">
              <h1 className="text-2xl font-semibold tracking-tight">{detail.name}</h1>
              <StatusBadge status={detail.status} size="md" />
            </div>
            <p className="mt-1 font-mono text-xs text-zinc-500 dark:text-zinc-400">
              {detail.sandbox} · {detail.image}
            </p>
            <p className="mt-0.5 font-mono text-xs text-zinc-500 dark:text-zinc-500">
              {detail.path}
            </p>
          </div>

          {/* Lifecycle Controls */}
          <div className="flex flex-wrap items-center gap-2">
            <button
              type="button"
              onClick={() => void loadWorkspace()}
              className="inline-flex items-center gap-1.5 rounded-xl border border-zinc-300 bg-white px-3 py-2 text-xs font-medium text-zinc-700 hover:bg-zinc-50 dark:border-zinc-700 dark:bg-zinc-900 dark:text-zinc-200 dark:hover:bg-zinc-800"
            >
              <RefreshCw className="h-3.5 w-3.5" />
              Refresh
            </button>

            <button
              type="button"
              onClick={() => navigate(`/logs?workspace=${encodeURIComponent(detail.name)}`)}
              className="inline-flex items-center gap-1.5 rounded-xl border border-zinc-300 bg-white px-3 py-2 text-xs font-medium text-zinc-700 hover:bg-zinc-50 dark:border-zinc-700 dark:bg-zinc-900 dark:text-zinc-200 dark:hover:bg-zinc-800"
            >
              <ScrollText className="h-3.5 w-3.5" />
              Logs
            </button>

            {!readOnly ? (
              running ? (
                <>
                  <button
                    type="button"
                    disabled={busyAction}
                    onClick={() => void handleQuickAction("stop")}
                    className="inline-flex items-center gap-1.5 rounded-xl border border-zinc-300 bg-white px-3 py-2 text-xs font-medium text-zinc-700 hover:bg-zinc-50 disabled:opacity-50 dark:border-zinc-700 dark:bg-zinc-900 dark:text-zinc-200 dark:hover:bg-zinc-800"
                  >
                    <Square className="h-3.5 w-3.5" />
                    Stop
                  </button>
                  <button
                    type="button"
                    disabled={busyAction}
                    onClick={() => void handleQuickAction("restart")}
                    className="inline-flex items-center gap-1.5 rounded-xl border border-zinc-300 bg-white px-3 py-2 text-xs font-medium text-zinc-700 hover:bg-zinc-50 disabled:opacity-50 dark:border-zinc-700 dark:bg-zinc-900 dark:text-zinc-200 dark:hover:bg-zinc-800"
                  >
                    <RotateCw className="h-3.5 w-3.5" />
                    Restart
                  </button>
                </>
              ) : (
                <button
                  type="button"
                  disabled={busyAction}
                  onClick={() => setStreamAction("start")}
                  className="inline-flex items-center gap-1.5 rounded-xl bg-emerald-600 px-3.5 py-2 text-xs font-medium text-white hover:bg-emerald-500 disabled:opacity-50"
                >
                  <Play className="h-3.5 w-3.5" />
                  Start
                </button>
              )
            ) : null}

            {!readOnly ? (
              <button
                type="button"
                disabled={busyAction}
                onClick={() => setStreamAction("rebuild")}
                className="inline-flex items-center gap-1.5 rounded-xl bg-sky-600 px-3.5 py-2 text-xs font-medium text-white hover:bg-sky-500 disabled:opacity-50"
              >
                <Hammer className="h-3.5 w-3.5" />
                Rebuild
              </button>
            ) : null}

            {!readOnly && running && capabilities.canLaunchHostEditors ? (
              <>
                <button
                  type="button"
                  disabled={busyAction}
                  onClick={() => void handleLaunchEditor("vscode")}
                  className="inline-flex items-center gap-1.5 rounded-xl border border-sky-500/30 bg-sky-500/10 px-3 py-2 text-xs font-medium text-sky-700 hover:bg-sky-500/20 disabled:opacity-50 dark:text-sky-300"
                >
                  <Code className="h-3.5 w-3.5" />
                  Open in VS Code
                </button>
                <button
                  type="button"
                  disabled={busyAction}
                  onClick={() => void handleLaunchEditor("zed")}
                  className="inline-flex items-center gap-1.5 rounded-xl border border-sky-500/30 bg-sky-500/10 px-3 py-2 text-xs font-medium text-sky-700 hover:bg-sky-500/20 disabled:opacity-50 dark:text-sky-300"
                >
                  <Code className="h-3.5 w-3.5" />
                  Open in Zed
                </button>
              </>
            ) : null}
          </div>
        </div>
      </div>

      {/* Agent Sessions & History Panel */}
      <section className="rounded-2xl border border-zinc-200 bg-white p-5 dark:border-zinc-800 dark:bg-zinc-900/75">
        <div className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
          <div className="flex flex-wrap items-center gap-2">
            <Bot className="h-4 w-4 text-sky-500" />
            <h2 className="text-sm font-semibold">Agent Sessions &amp; History</h2>
            {agentMetrics && (agentMetrics.totalSessions > 0 || agentMetrics.totalTurns > 0) ? (
              <span className="rounded-full bg-zinc-100 px-2 py-0.5 font-mono text-[11px] text-zinc-600 dark:bg-zinc-800 dark:text-zinc-300">
                30d: {formatTokens(agentMetrics.inputTokens + agentMetrics.outputTokens)} tok ·{" "}
                {formatCost(agentMetrics.costUsd, agentMetrics.costReported)}
              </span>
            ) : null}
          </div>

          <div className="flex flex-wrap items-center gap-1.5">
            {!readOnly
              ? AGENT_KINDS.map((kind) => (
                  <button
                    key={kind}
                    type="button"
                    onClick={() => setLaunchAgentModal({ open: true, agent: kind })}
                    className={`inline-flex items-center gap-1 rounded-xl border px-2.5 py-1.5 text-xs font-medium transition ${AGENT_META[kind].buttonClass}`}
                  >
                    <Plus className="h-3 w-3" />
                    {AGENT_META[kind].label}
                  </button>
                ))
              : null}
            <button
              type="button"
              onClick={() => navigate(`/agents?workspace=${encodeURIComponent(detail.name)}`)}
              className="text-xs font-medium text-sky-600 hover:underline sm:ml-2 dark:text-sky-400"
            >
              View in Agents →
            </button>
          </div>
        </div>

        <div className="mt-3 flex flex-wrap items-center justify-between gap-2">
          <div
            role="tablist"
            aria-label="Workspace agent sessions view"
            className="inline-flex rounded-xl border border-zinc-200 bg-zinc-50 p-0.5 dark:border-zinc-800 dark:bg-zinc-950"
          >
            <button
              type="button"
              role="tab"
              aria-selected={agentSectionTab === "mission_control"}
              onClick={() => setAgentSectionTab("mission_control")}
              className={`inline-flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs font-medium transition ${
                agentSectionTab === "mission_control"
                  ? "bg-white text-zinc-900 shadow-xs dark:bg-zinc-800 dark:text-zinc-100"
                  : "text-zinc-500 hover:text-zinc-800 dark:text-zinc-400 dark:hover:text-zinc-200"
              }`}
            >
              <Bot className="h-3.5 w-3.5" />
              Mission Control ({agentSessions.length})
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={agentSectionTab === "cli_sessions"}
              onClick={() => setAgentSectionTab("cli_sessions")}
              className={`inline-flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs font-medium transition ${
                agentSectionTab === "cli_sessions"
                  ? "bg-white text-zinc-900 shadow-xs dark:bg-zinc-800 dark:text-zinc-100"
                  : "text-zinc-500 hover:text-zinc-800 dark:text-zinc-400 dark:hover:text-zinc-200"
              }`}
            >
              <Terminal className="h-3.5 w-3.5" />
              CLI Sessions
            </button>
          </div>
        </div>

        {agentSectionTab === "cli_sessions" ? (
          <div className="mt-3">
            <DiscoveredSessionsPanel workspace={detail.name} readOnly={readOnly} />
          </div>
        ) : agentSessions.length === 0 ? (
          <p className="mt-3 text-xs text-zinc-500 dark:text-zinc-400">
            No ACP agent sessions recorded for this workspace yet.
          </p>
        ) : (
          <div className="mt-3 divide-y divide-zinc-100 overflow-hidden rounded-xl border border-zinc-200 dark:divide-zinc-800 dark:border-zinc-800">
            {agentSessions.map((session) => {
              const totalTok = session.metrics.inputTokens + session.metrics.outputTokens;
              return (
                <button
                  key={session.id}
                  type="button"
                  onClick={() =>
                    navigate(
                      `/workspaces/${encodeURIComponent(detail.name)}/agents/${encodeURIComponent(session.id)}`,
                    )
                  }
                  className="flex w-full flex-col gap-2 px-3.5 py-3 text-left transition hover:bg-zinc-50 sm:flex-row sm:items-center sm:justify-between dark:hover:bg-zinc-800/50"
                >
                  <div className="min-w-0 flex-1 space-y-1">
                    <div className="flex flex-wrap items-center gap-2">
                      <AgentBadge agent={session.agent} />
                      <AgentStatusBadge status={session.status} />
                      <span className="truncate text-xs font-semibold text-zinc-900 dark:text-zinc-100">
                        {session.title || "Untitled session"}
                      </span>
                    </div>
                    <div className="flex flex-wrap items-center gap-2 font-mono text-[11px] text-zinc-500 dark:text-zinc-400">
                      <span className="truncate">{session.workdir}</span>
                      <span>·</span>
                      <span>{formatRelativeTime(session.updatedAt)}</span>
                    </div>
                  </div>

                  <div className="flex shrink-0 items-center gap-2 font-mono text-[11px] text-zinc-600 dark:text-zinc-300">
                    <span>
                      {formatTokens(totalTok)} tok ·{" "}
                      {formatCost(session.metrics.costUsd, session.metrics.costReported)}
                    </span>
                    <ChevronRight className="h-3.5 w-3.5 text-zinc-400" />
                  </div>
                </button>
              );
            })}
          </div>
        )}
      </section>

      {/* Interactive Ports Panel */}
      <section className="rounded-2xl border border-zinc-200 bg-white p-5 dark:border-zinc-800 dark:bg-zinc-900/75">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2">
            <Network className="h-4 w-4 text-sky-500" />
            <h2 className="text-sm font-semibold">Port Forwards</h2>
          </div>
          {!readOnly && detail.ports.length > 0 ? (
            <button
              type="button"
              disabled={stoppingPort !== null}
              onClick={() => void handleStopPort("all")}
              className="inline-flex items-center gap-1 text-xs font-medium text-rose-600 hover:underline disabled:opacity-50 dark:text-rose-400"
            >
              <Trash2 className="h-3.5 w-3.5" />
              Stop All Forwards
            </button>
          ) : null}
        </div>

        {detail.ports.length === 0 ? (
          <p className="mt-3 text-xs text-zinc-500 dark:text-zinc-400">
            No active loopback port forwards.
          </p>
        ) : (
          <div className="mt-3 divide-y divide-zinc-100 rounded-xl border border-zinc-200 dark:divide-zinc-800 dark:border-zinc-800">
            {detail.ports.map((port) => (
              <div
                key={`${port.hostPort}-${port.sandboxPort}`}
                className="flex flex-wrap items-center justify-between gap-2 px-3.5 py-2.5 text-xs"
              >
                <div className="flex flex-wrap items-center gap-2.5">
                  {capabilities.canOpenLocalhostPorts ? (
                    <a
                      href={port.url}
                      target="_blank"
                      rel="noreferrer"
                      className="inline-flex items-center gap-1 font-mono font-semibold text-sky-600 hover:underline dark:text-sky-400"
                    >
                      {port.url}
                      <ExternalLink className="h-3 w-3" />
                    </a>
                  ) : (
                    <span className="font-mono font-semibold text-zinc-700 dark:text-zinc-300">
                      127.0.0.1:{port.hostPort}
                    </span>
                  )}
                  <span className="font-mono text-zinc-500">sandbox :{port.sandboxPort}</span>
                  <span className="rounded-md bg-zinc-100 px-1.5 py-0.5 text-[11px] text-zinc-600 dark:bg-zinc-800 dark:text-zinc-400">
                    {port.source || "manual"}
                  </span>
                </div>

                {!readOnly ? (
                  <button
                    type="button"
                    disabled={stoppingPort !== null}
                    onClick={() => void handleStopPort(port.hostPort)}
                    className="inline-flex items-center gap-1 rounded-lg border border-zinc-200 px-2 py-1 text-[11px] font-medium text-zinc-600 hover:border-rose-500/40 hover:text-rose-500 disabled:opacity-50 dark:border-zinc-700 dark:text-zinc-300"
                  >
                    <Trash2 className="h-3 w-3" />
                    Stop
                  </button>
                ) : null}
              </div>
            ))}
          </div>
        )}

        {!readOnly ? (
          <form onSubmit={handleExposePorts} className="mt-4 flex flex-col gap-2 sm:flex-row">
            <input
              type="text"
              aria-label="Ports to expose"
              placeholder="Expose port(s), e.g. 4200, 5173"
              value={portInput}
              onChange={(event) => setPortInput(event.target.value)}
              disabled={exposingPorts}
              className="flex-1 rounded-xl border border-zinc-300 bg-zinc-50 px-3.5 py-2 font-mono text-xs text-zinc-900 placeholder:text-zinc-400 focus:border-sky-500 focus:outline-none dark:border-zinc-700 dark:bg-zinc-950 dark:text-zinc-100"
            />
            <button
              type="submit"
              disabled={exposingPorts || portInput.trim().length === 0}
              className="inline-flex items-center justify-center gap-1.5 rounded-xl bg-sky-600 px-4 py-2 text-xs font-medium text-white hover:bg-sky-500 disabled:opacity-50"
            >
              {exposingPorts ? (
                <Loader2 className="h-3.5 w-3.5 animate-spin" />
              ) : (
                <Plus className="h-3.5 w-3.5" />
              )}
              Expose Port
            </button>
          </form>
        ) : null}

        {detail.remotes.length > 0 ? (
          <div className="mt-4 border-t border-zinc-100 pt-4 dark:border-zinc-800">
            <h3 className="text-xs font-semibold text-zinc-500 uppercase dark:text-zinc-400">
              Active Tailscale Remotes
            </h3>
            <div className="mt-2 flex flex-wrap gap-2">
              {detail.remotes.map((remote) => (
                <a
                  key={`${remote.name}-${remote.httpsPort}`}
                  href={remote.url}
                  target="_blank"
                  rel="noreferrer"
                  className="inline-flex items-center gap-1.5 rounded-xl border border-emerald-500/30 bg-emerald-500/10 px-3 py-1.5 font-mono text-xs text-emerald-700 hover:bg-emerald-500/20 dark:text-emerald-300"
                >
                  <Globe className="h-3.5 w-3.5" />
                  {remote.name ? `${remote.name} · ` : ""}
                  {remote.url}
                  <ExternalLink className="h-3 w-3" />
                </a>
              ))}
            </div>
          </div>
        ) : null}
      </section>

      {/* Grid of Details */}
      <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
        {/* Persistent Volumes */}
        <section className="rounded-2xl border border-zinc-200 bg-white p-5 dark:border-zinc-800 dark:bg-zinc-900/75">
          <div className="flex items-center gap-2">
            <HardDrive className="h-4 w-4 text-sky-500" />
            <h2 className="text-sm font-semibold">Persistent Volumes</h2>
          </div>
          <dl className="mt-3 space-y-2.5 text-xs">
            <div className="rounded-xl bg-zinc-50 p-3 dark:bg-zinc-950/60">
              <dt className="text-zinc-500 dark:text-zinc-400">Projects Volume</dt>
              <dd className="mt-0.5 font-mono text-zinc-900 dark:text-zinc-100">
                {detail.projectsVolume || "—"}
              </dd>
            </div>
            <div className="rounded-xl bg-zinc-50 p-3 dark:bg-zinc-950/60">
              <dt className="text-zinc-500 dark:text-zinc-400">Config Volume</dt>
              <dd className="mt-0.5 font-mono text-zinc-900 dark:text-zinc-100">
                {detail.configVolume || "—"}
              </dd>
            </div>
          </dl>
        </section>

        {/* .dotdev.yml Summary */}
        <section className="rounded-2xl border border-zinc-200 bg-white p-5 dark:border-zinc-800 dark:bg-zinc-900/75">
          <div className="flex items-center gap-2">
            <Package className="h-4 w-4 text-sky-500" />
            <h2 className="text-sm font-semibold">.dotdev.yml Configuration</h2>
          </div>
          <div className="mt-3 space-y-3 text-xs">
            <div>
              <div className="text-zinc-500 dark:text-zinc-400">Packages</div>
              <div className="mt-1 flex flex-wrap gap-1.5">
                {detail.packages.length > 0 ? (
                  detail.packages.map((pkg) => (
                    <span
                      key={pkg}
                      className="rounded-md bg-zinc-100 px-2 py-0.5 font-mono text-zinc-800 dark:bg-zinc-800 dark:text-zinc-200"
                    >
                      {pkg}
                    </span>
                  ))
                ) : (
                  <span className="text-zinc-400">None</span>
                )}
              </div>
            </div>

            <div>
              <div className="text-zinc-500 dark:text-zinc-400">Declared Ports</div>
              <div className="mt-1 flex flex-wrap gap-1.5">
                {detail.declaredPorts.length > 0 ? (
                  detail.declaredPorts.map((port) => (
                    <span
                      key={port}
                      className="rounded-md bg-zinc-100 px-2 py-0.5 font-mono text-zinc-800 dark:bg-zinc-800 dark:text-zinc-200"
                    >
                      {port}
                    </span>
                  ))
                ) : (
                  <span className="text-zinc-400">None</span>
                )}
              </div>
            </div>

            <div>
              <div className="text-zinc-500 dark:text-zinc-400">Extra Binaries</div>
              <div className="mt-1 flex flex-wrap gap-1.5">
                {detail.extraBinaries.length > 0 ? (
                  detail.extraBinaries.map((bin) => (
                    <span
                      key={bin}
                      className="rounded-md bg-zinc-100 px-2 py-0.5 font-mono text-zinc-800 dark:bg-zinc-800 dark:text-zinc-200"
                    >
                      {bin}
                    </span>
                  ))
                ) : (
                  <span className="text-zinc-400">None</span>
                )}
              </div>
            </div>

            <div className="flex items-center justify-between rounded-xl bg-zinc-50 px-3 py-2 dark:bg-zinc-950/60">
              <span className="text-zinc-500 dark:text-zinc-400">Allow Package Registries</span>
              <span className="font-mono font-semibold">
                {detail.allowRegistries ? "Enabled" : "Disabled"}
              </span>
            </div>
          </div>
        </section>

        {/* Effective Network Policy */}
        <section className="rounded-2xl border border-zinc-200 bg-white p-5 dark:border-zinc-800 dark:bg-zinc-900/75">
          <div className="flex items-center gap-2">
            <Shield className="h-4 w-4 text-sky-500" />
            <h2 className="text-sm font-semibold">Effective Network Policy</h2>
          </div>

          <div className="mt-3 space-y-3 text-xs">
            <div>
              <div className="text-zinc-500 dark:text-zinc-400">
                Allowed Outbound Hosts ({detail.effectiveAllowHosts.length})
              </div>
              <div className="mt-1.5 flex max-h-40 flex-wrap gap-1.5 overflow-y-auto">
                {detail.effectiveAllowHosts.length > 0 ? (
                  detail.effectiveAllowHosts.map((host) => {
                    const isWsSpecific = detail.workspaceAllowHosts.includes(host);
                    return (
                      <span
                        key={host}
                        className={`rounded-md border px-2 py-0.5 font-mono ${
                          isWsSpecific
                            ? "border-sky-500/30 bg-sky-500/10 text-sky-700 dark:text-sky-300"
                            : "border-zinc-200 bg-zinc-100 text-zinc-700 dark:border-zinc-800 dark:bg-zinc-800/80 dark:text-zinc-300"
                        }`}
                      >
                        {host}
                      </span>
                    );
                  })
                ) : (
                  <span className="text-zinc-400">Default deny (no hosts allowed)</span>
                )}
              </div>
            </div>

            <div>
              <div className="text-zinc-500 dark:text-zinc-400">
                Allowed Binaries ({detail.effectiveBinaries.length})
              </div>
              <div className="mt-1.5 flex flex-wrap gap-1.5">
                {detail.effectiveBinaries.length > 0 ? (
                  detail.effectiveBinaries.map((bin) => (
                    <span
                      key={bin}
                      className="rounded-md bg-zinc-100 px-2 py-0.5 font-mono text-zinc-700 dark:bg-zinc-800 dark:text-zinc-300"
                    >
                      {bin}
                    </span>
                  ))
                ) : (
                  <span className="text-zinc-400">None</span>
                )}
              </div>
            </div>
          </div>
        </section>

        {/* Credentials & Signing */}
        <section className="space-y-4 rounded-2xl border border-zinc-200 bg-white p-5 dark:border-zinc-800 dark:bg-zinc-900/75">
          <div>
            <div className="flex items-center gap-2">
              <KeyRound className="h-4 w-4 text-sky-500" />
              <h2 className="text-sm font-semibold">Credentials & Git Signing</h2>
            </div>
            <p className="mt-1 text-xs text-zinc-500 dark:text-zinc-400">
              Metadata only — raw secret values and private keys never leave the host CLI.
            </p>
          </div>

          <div className="space-y-2 text-xs">
            <div className="font-medium text-zinc-600 dark:text-zinc-300">
              Attached Credentials ({detail.creds.length})
            </div>
            {detail.creds.length === 0 ? (
              <p className="text-zinc-400">No credentials configured.</p>
            ) : (
              <div className="space-y-2">
                {detail.creds.map((cred) => (
                  <div
                    key={`${cred.scope}-${cred.name}`}
                    className="rounded-xl border border-zinc-200 bg-zinc-50 p-2.5 dark:border-zinc-800 dark:bg-zinc-950/60"
                  >
                    <div className="flex items-center justify-between gap-2">
                      <span className="font-mono font-semibold text-zinc-900 dark:text-zinc-100">
                        {cred.name}
                      </span>
                      <span className="rounded bg-zinc-200 px-1.5 py-0.5 text-[10px] font-medium uppercase dark:bg-zinc-800">
                        {cred.scope}
                      </span>
                    </div>
                    {cred.allowHosts.length > 0 ? (
                      <div className="mt-1.5 flex flex-wrap gap-1">
                        {cred.allowHosts.map((host) => (
                          <span
                            key={host}
                            className="font-mono text-[11px] text-zinc-500 dark:text-zinc-400"
                          >
                            {host}
                          </span>
                        ))}
                      </div>
                    ) : null}
                  </div>
                ))}
              </div>
            )}
          </div>

          <div className="border-t border-zinc-100 pt-3 text-xs dark:border-zinc-800">
            <div className="font-medium text-zinc-600 dark:text-zinc-300">Git Signing</div>
            {detail.signing?.configured ? (
              <div className="mt-2 space-y-2 rounded-xl bg-zinc-50 p-3 dark:bg-zinc-950/60">
                <div className="flex flex-wrap justify-between gap-2">
                  <span className="font-medium">
                    {detail.signing.username} &lt;{detail.signing.email}&gt;
                  </span>
                  <span className="font-mono text-zinc-500">{detail.signing.alias}</span>
                </div>
                {detail.signing.pubKey ? (
                  <div className="flex items-center justify-between gap-2 rounded-lg border border-zinc-200 bg-white px-2.5 py-1.5 dark:border-zinc-800 dark:bg-zinc-900">
                    <code className="truncate text-[11px] text-zinc-600 dark:text-zinc-300">
                      {detail.signing.pubKey}
                    </code>
                    <button
                      type="button"
                      onClick={() =>
                        void handleCopyText(detail.signing?.pubKey ?? "", "Public key")
                      }
                      aria-label="Copy signing public key"
                      className="shrink-0 rounded p-1 text-zinc-500 hover:bg-zinc-100 hover:text-zinc-900 dark:hover:bg-zinc-800 dark:hover:text-zinc-100"
                    >
                      <Copy className="h-3.5 w-3.5" />
                    </button>
                  </div>
                ) : null}
              </div>
            ) : (
              <p className="mt-1 text-zinc-400">Git SSH signing not configured.</p>
            )}
          </div>
        </section>
      </div>

      <ActionOutputModal
        open={streamAction !== null}
        workspaceName={workspaceName}
        action={streamAction}
        onClose={() => setStreamAction(null)}
        onCompleted={() => void loadWorkspace()}
      />

      <LaunchAgentModal
        open={launchAgentModal.open}
        onClose={() => setLaunchAgentModal((prev) => ({ ...prev, open: false }))}
        workspaces={[detail]}
        initialWorkspace={detail.name}
        initialAgent={launchAgentModal.agent}
        onCreated={(created: AgentSessionDetail) => {
          setLaunchAgentModal((prev) => ({ ...prev, open: false }));
          navigate(
            `/workspaces/${encodeURIComponent(created.workspace)}/agents/${encodeURIComponent(created.id)}`,
          );
        }}
      />
    </div>
  );
}
