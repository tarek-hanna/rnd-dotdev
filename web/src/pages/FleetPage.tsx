import {
  Activity,
  Bot,
  ChevronRight,
  Code,
  ExternalLink,
  Globe,
  Hammer,
  Loader2,
  Play,
  PowerOff,
  RefreshCw,
  RotateCw,
  ScrollText,
  Square,
  Terminal,
} from "lucide-react";
import { useCallback, useEffect, useMemo, useState } from "react";
import { api } from "../api/client";
import { subscribeAgentFleetStream } from "../api/sse";
import type {
  AgentSessionSummary,
  EditorTarget,
  SystemInfoResponse,
  WorkspaceAction,
  WorkspaceSummary,
} from "../api/types";
import { ActionOutputModal } from "../components/ActionOutputModal";
import { ConfirmDialog } from "../components/ConfirmDialog";
import { StatusBadge } from "../components/StatusBadge";
import { useAuth } from "../context/AuthContext";
import { useRouter } from "../context/RouterContext";
import { useToast } from "../context/ToastContext";
import { useClientCapabilities } from "../hooks/useClientCapabilities";
import { isAttentionStatus } from "../utils/agentFormat";

function isRunningStatus(status: string): boolean {
  const normalized = status.trim().toLowerCase();
  return normalized === "running" || normalized === "ready";
}

export function FleetPage() {
  const { auth } = useAuth();
  const { navigate } = useRouter();
  const { pushToast } = useToast();
  const capabilities = useClientCapabilities(Boolean(auth?.hostCapabilities.editors));

  const [workspaces, setWorkspaces] = useState<WorkspaceSummary[]>([]);
  const [agentSessions, setAgentSessions] = useState<AgentSessionSummary[]>([]);
  const [sysInfo, setSysInfo] = useState<SystemInfoResponse | null>(null);
  const [loading, setLoading] = useState<boolean>(true);
  const [refreshing, setRefreshing] = useState<boolean>(false);
  const [error, setError] = useState<string>("");

  const [busyWorkspace, setBusyWorkspace] = useState<string | null>(null);
  const [confirmStopAll, setConfirmStopAll] = useState<boolean>(false);
  const [stoppingAll, setStoppingAll] = useState<boolean>(false);
  const [streamModal, setStreamModal] = useState<{
    open: boolean;
    workspace: string;
    action: WorkspaceAction | null;
  }>({ open: false, workspace: "", action: null });

  const readOnly = Boolean(auth?.readOnly || sysInfo?.readOnly);

  const loadData = useCallback(async (isRefresh = false) => {
    if (isRefresh) {
      setRefreshing(true);
    } else {
      setLoading(true);
    }
    setError("");
    try {
      const [wsRes, infoRes, agentsRes] = await Promise.all([
        api.listWorkspaces(),
        api.getSystemInfo(),
        api
          .listAgentSessions({ archived: false })
          .catch(() => ({ sessions: [] as AgentSessionSummary[], pendingAttentionCount: 0 })),
      ]);
      setWorkspaces(wsRes.workspaces ?? []);
      setSysInfo(infoRes);
      setAgentSessions((agentsRes.sessions ?? []).filter((s) => s.status !== "archived"));
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to load fleet status");
    } finally {
      setLoading(false);
      setRefreshing(false);
    }
  }, []);

  useEffect(() => {
    void loadData(false);
  }, [loadData]);

  useEffect(() => {
    return subscribeAgentFleetStream({
      onFleet: () => {
        void api
          .listAgentSessions({ archived: false })
          .then((res) =>
            setAgentSessions((res.sessions ?? []).filter((s) => s.status !== "archived")),
          )
          .catch(() => {
            // Non-blocking refresh.
          });
      },
    });
  }, []);

  const agentsByWorkspace = useMemo(() => {
    const map = new Map<string, { total: number; working: number; attention: number }>();
    for (const session of agentSessions) {
      const current = map.get(session.workspace) ?? { total: 0, working: 0, attention: 0 };
      current.total += 1;
      if (session.status === "working" || session.status === "starting") {
        current.working += 1;
      }
      if (isAttentionStatus(session.status)) {
        current.attention += 1;
      }
      map.set(session.workspace, current);
    }
    return map;
  }, [agentSessions]);

  const runningCount = workspaces.filter((ws) => isRunningStatus(ws.status)).length;
  const passedChecks = sysInfo ? sysInfo.doctorChecks.filter((check) => check.ok).length : 0;

  const handleQuickAction = async (workspaceName: string, action: "stop" | "restart") => {
    setBusyWorkspace(workspaceName);
    try {
      const result = await api.runWorkspaceAction(workspaceName, action);
      pushToast(result.message || `${workspaceName}: ${action} complete`, "success");
      await loadData(true);
    } catch (err) {
      pushToast(
        err instanceof Error ? err.message : `Failed to ${action} ${workspaceName}`,
        "error",
      );
    } finally {
      setBusyWorkspace(null);
    }
  };

  const handleOpenStreamAction = (workspaceName: string, action: WorkspaceAction) => {
    setStreamModal({ open: true, workspace: workspaceName, action });
  };

  const handleLaunchEditor = async (workspaceName: string, target: EditorTarget) => {
    setBusyWorkspace(workspaceName);
    try {
      const result = await api.openWorkspaceEditor(workspaceName, target);
      pushToast(
        result.message || `Opening ${workspaceName} in ${target === "vscode" ? "VS Code" : "Zed"}`,
        "success",
      );
    } catch (err) {
      pushToast(err instanceof Error ? err.message : `Failed to launch ${target}`, "error");
    } finally {
      setBusyWorkspace(null);
    }
  };

  const handleStopAll = async () => {
    setStoppingAll(true);
    try {
      const result = await api.stopAllWorkspaces();
      const count = result.stopped.length;
      if (result.errors && result.errors.length > 0) {
        pushToast(`Stopped ${count} workspace(s) with ${result.errors.length} error(s)`, "error");
      } else {
        pushToast(
          count > 0 ? `Stopped ${count} workspace(s)` : "No running workspaces to stop",
          "success",
        );
      }
      setConfirmStopAll(false);
      await loadData(true);
    } catch (err) {
      pushToast(err instanceof Error ? err.message : "Failed to stop workspaces", "error");
    } finally {
      setStoppingAll(false);
    }
  };

  return (
    <div className="space-y-6">
      {/* Page Header */}
      <div className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
        <div>
          <h1 className="text-2xl font-semibold tracking-tight">Workspace Fleet</h1>
          <p className="mt-1 text-sm text-zinc-600 dark:text-zinc-400">
            Monitor OpenShell sandboxes, exposed ports, and remote endpoints.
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
          {!readOnly && runningCount > 0 ? (
            <button
              type="button"
              onClick={() => setConfirmStopAll(true)}
              className="inline-flex items-center gap-1.5 rounded-xl border border-rose-500/30 bg-rose-500/10 px-3.5 py-2 text-xs font-medium text-rose-600 transition hover:bg-rose-500/20 dark:text-rose-300"
            >
              <PowerOff className="h-3.5 w-3.5" />
              Stop All ({runningCount})
            </button>
          ) : null}
        </div>
      </div>

      {/* Host Health Bar */}
      {sysInfo ? (
        <div className="flex flex-wrap items-center justify-between gap-3 rounded-2xl border border-zinc-200 bg-white px-4 py-3.5 dark:border-zinc-800 dark:bg-zinc-900/70">
          <div className="flex flex-wrap items-center gap-3">
            <div className="flex items-center gap-2">
              <Activity
                className={`h-4 w-4 ${sysInfo.doctorOk ? "text-emerald-500" : "text-amber-500"}`}
              />
              <span className="text-sm font-medium">
                Host {sysInfo.doctorOk ? "Healthy" : "Attention Needed"}
              </span>
            </div>
            <span className="rounded-full bg-zinc-100 px-2.5 py-0.5 font-mono text-xs text-zinc-600 dark:bg-zinc-800 dark:text-zinc-300">
              {passedChecks}/{sysInfo.doctorChecks.length} checks passing
            </span>
            <span className="rounded-full bg-zinc-100 px-2.5 py-0.5 font-mono text-xs text-zinc-600 dark:bg-zinc-800 dark:text-zinc-300">
              {runningCount}/{workspaces.length} running
            </span>
            {sysInfo.remoteUrl ? (
              <a
                href={sysInfo.remoteUrl}
                target="_blank"
                rel="noreferrer"
                className="inline-flex items-center gap-1 rounded-full border border-sky-500/30 bg-sky-500/10 px-2.5 py-0.5 font-mono text-xs text-sky-600 hover:bg-sky-500/20 dark:text-sky-300"
              >
                <Globe className="h-3 w-3" />
                Tailscale Remote
                <ExternalLink className="h-3 w-3" />
              </a>
            ) : null}
          </div>

          <button
            type="button"
            onClick={() => navigate("/settings")}
            className="text-xs font-medium text-sky-600 hover:underline dark:text-sky-400"
          >
            View Doctor Details →
          </button>
        </div>
      ) : null}

      {/* Main Fleet Content */}
      {loading ? (
        <div className="flex flex-col items-center justify-center rounded-2xl border border-zinc-200 bg-white py-16 dark:border-zinc-800 dark:bg-zinc-900/50">
          <Loader2 className="h-6 w-6 animate-spin text-sky-500" />
          <p className="mt-3 text-sm text-zinc-500">Loading workspaces…</p>
        </div>
      ) : error ? (
        <div className="rounded-2xl border border-rose-500/30 bg-rose-500/10 p-5 text-sm text-rose-700 dark:text-rose-200">
          <p className="font-medium">Could not load workspace fleet</p>
          <p className="mt-1 opacity-90">{error}</p>
        </div>
      ) : workspaces.length === 0 ? (
        <div className="rounded-2xl border border-dashed border-zinc-300 bg-white px-6 py-14 text-center dark:border-zinc-800 dark:bg-zinc-900/40">
          <Terminal className="mx-auto h-8 w-8 text-zinc-400" />
          <h2 className="mt-3 text-base font-semibold">No workspaces tracked yet</h2>
          <p className="mx-auto mt-1 max-w-md text-sm text-zinc-500 dark:text-zinc-400">
            Run <code className="font-mono">dotdev start</code> inside a project directory to spin
            up an OpenShell sandbox and see it appear here.
          </p>
        </div>
      ) : (
        <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
          {workspaces.map((ws) => {
            const running = isRunningStatus(ws.status);
            const busy = busyWorkspace === ws.name;
            const wsAgents = agentsByWorkspace.get(ws.name);

            return (
              <article
                key={ws.name}
                className="flex flex-col justify-between rounded-2xl border border-zinc-200 bg-white p-5 transition hover:border-zinc-300 dark:border-zinc-800/90 dark:bg-zinc-900/75 dark:hover:border-zinc-700"
              >
                <div>
                  <div className="flex items-start justify-between gap-3">
                    <button
                      type="button"
                      onClick={() => navigate(`/workspaces/${encodeURIComponent(ws.name)}`)}
                      className="group min-w-0 text-left"
                    >
                      <div className="flex items-center gap-1.5">
                        <h2 className="truncate text-base font-semibold text-zinc-900 group-hover:text-sky-600 dark:text-zinc-100 dark:group-hover:text-sky-400">
                          {ws.name}
                        </h2>
                        <ChevronRight className="h-4 w-4 shrink-0 text-zinc-400 transition group-hover:translate-x-0.5 group-hover:text-sky-500" />
                      </div>
                      <p className="mt-0.5 truncate font-mono text-xs text-zinc-500 dark:text-zinc-400">
                        {ws.sandbox || "no-sandbox"}
                      </p>
                    </button>
                    <StatusBadge status={ws.status} />
                  </div>

                  <div className="mt-3 space-y-1 text-xs text-zinc-500 dark:text-zinc-400">
                    <div className="truncate font-mono" title={ws.image}>
                      <span className="text-zinc-400 dark:text-zinc-500">image: </span>
                      {ws.image || "default"}
                    </div>
                    <div className="truncate font-mono" title={ws.path}>
                      <span className="text-zinc-400 dark:text-zinc-500">path: </span>
                      {ws.path}
                    </div>
                  </div>

                  {/* Live Agent Status Pill */}
                  {wsAgents && wsAgents.total > 0 ? (
                    <div className="mt-3">
                      <button
                        type="button"
                        onClick={() => navigate(`/agents?workspace=${encodeURIComponent(ws.name)}`)}
                        className={`inline-flex items-center gap-1.5 rounded-full border px-2.5 py-1 text-[11px] font-medium transition ${
                          wsAgents.attention > 0
                            ? "border-amber-500/40 bg-amber-500/12 text-amber-800 hover:bg-amber-500/20 dark:text-amber-200"
                            : wsAgents.working > 0
                              ? "border-sky-500/35 bg-sky-500/10 text-sky-700 hover:bg-sky-500/20 dark:text-sky-300"
                              : "border-zinc-200 bg-zinc-50 text-zinc-700 hover:bg-zinc-100 dark:border-zinc-700 dark:bg-zinc-800/80 dark:text-zinc-200"
                        }`}
                      >
                        <Bot className="h-3 w-3 shrink-0" />
                        <span>
                          {wsAgents.attention > 0
                            ? `${wsAgents.attention} needs approval`
                            : wsAgents.working > 0
                              ? `${wsAgents.working} working`
                              : `${wsAgents.total} active agent${wsAgents.total === 1 ? "" : "s"}`}
                        </span>
                      </button>
                    </div>
                  ) : null}

                  {/* Ports & Remotes */}
                  {ws.ports.length > 0 || ws.remotes.length > 0 ? (
                    <div className="mt-4 flex flex-wrap gap-1.5">
                      {ws.ports.map((port) =>
                        capabilities.canOpenLocalhostPorts ? (
                          <a
                            key={`${ws.name}-port-${port.hostPort}-${port.sandboxPort}`}
                            href={port.url}
                            target="_blank"
                            rel="noreferrer"
                            className="inline-flex items-center gap-1 rounded-lg border border-zinc-200 bg-zinc-50 px-2 py-1 font-mono text-[11px] text-zinc-700 transition hover:border-sky-500/40 hover:text-sky-600 dark:border-zinc-700/80 dark:bg-zinc-950/60 dark:text-zinc-300 dark:hover:text-sky-300"
                          >
                            :{port.hostPort}
                            {port.hostPort !== port.sandboxPort ? `→${port.sandboxPort}` : ""}
                            <ExternalLink className="h-3 w-3 opacity-70" />
                          </a>
                        ) : (
                          <span
                            key={`${ws.name}-port-${port.hostPort}-${port.sandboxPort}`}
                            title="Host loopback port (accessible on host Mac only)"
                            className="inline-flex items-center gap-1 rounded-lg border border-zinc-200 bg-zinc-100 px-2 py-1 font-mono text-[11px] text-zinc-600 dark:border-zinc-800 dark:bg-zinc-950/60 dark:text-zinc-400"
                          >
                            localhost:{port.hostPort}
                            {port.hostPort !== port.sandboxPort ? `→${port.sandboxPort}` : ""}
                          </span>
                        ),
                      )}

                      {ws.remotes.map((remote) => (
                        <a
                          key={`${ws.name}-remote-${remote.name}-${remote.httpsPort}`}
                          href={remote.url}
                          target="_blank"
                          rel="noreferrer"
                          className="inline-flex items-center gap-1 rounded-lg border border-emerald-500/30 bg-emerald-500/10 px-2 py-1 font-mono text-[11px] text-emerald-700 transition hover:bg-emerald-500/20 dark:text-emerald-300"
                        >
                          <Globe className="h-3 w-3" />
                          {remote.name || `:${remote.httpsPort}`}
                          <ExternalLink className="h-3 w-3 opacity-80" />
                        </a>
                      ))}
                    </div>
                  ) : null}
                </div>

                {/* Actions Footer */}
                <div className="mt-5 flex flex-wrap items-center justify-between gap-2 border-t border-zinc-100 pt-3.5 dark:border-zinc-800/80">
                  <div className="flex flex-wrap items-center gap-1.5">
                    {!readOnly ? (
                      running ? (
                        <>
                          <button
                            type="button"
                            disabled={busy}
                            onClick={() => void handleQuickAction(ws.name, "stop")}
                            className="inline-flex items-center gap-1 rounded-lg border border-zinc-300 bg-white px-2.5 py-1.5 text-xs font-medium text-zinc-700 transition hover:bg-zinc-100 disabled:opacity-50 dark:border-zinc-700 dark:bg-zinc-800 dark:text-zinc-200 dark:hover:bg-zinc-700"
                          >
                            <Square className="h-3 w-3" />
                            Stop
                          </button>
                          <button
                            type="button"
                            disabled={busy}
                            onClick={() => void handleQuickAction(ws.name, "restart")}
                            className="inline-flex items-center gap-1 rounded-lg border border-zinc-300 bg-white px-2.5 py-1.5 text-xs font-medium text-zinc-700 transition hover:bg-zinc-100 disabled:opacity-50 dark:border-zinc-700 dark:bg-zinc-800 dark:text-zinc-200 dark:hover:bg-zinc-700"
                          >
                            <RotateCw className="h-3 w-3" />
                            Restart
                          </button>
                        </>
                      ) : (
                        <button
                          type="button"
                          disabled={busy}
                          onClick={() => handleOpenStreamAction(ws.name, "start")}
                          className="inline-flex items-center gap-1 rounded-lg bg-emerald-600 px-2.5 py-1.5 text-xs font-medium text-white transition hover:bg-emerald-500 disabled:opacity-50"
                        >
                          <Play className="h-3 w-3" />
                          Start
                        </button>
                      )
                    ) : null}

                    {!readOnly ? (
                      <button
                        type="button"
                        disabled={busy}
                        onClick={() => handleOpenStreamAction(ws.name, "rebuild")}
                        className="inline-flex items-center gap-1 rounded-lg border border-zinc-300 bg-white px-2.5 py-1.5 text-xs font-medium text-zinc-700 transition hover:bg-zinc-100 disabled:opacity-50 dark:border-zinc-700 dark:bg-zinc-800 dark:text-zinc-200 dark:hover:bg-zinc-700"
                      >
                        <Hammer className="h-3 w-3" />
                        Rebuild
                      </button>
                    ) : null}

                    <button
                      type="button"
                      onClick={() => navigate(`/logs?workspace=${encodeURIComponent(ws.name)}`)}
                      className="inline-flex items-center gap-1 rounded-lg border border-zinc-200 px-2.5 py-1.5 text-xs font-medium text-zinc-600 transition hover:bg-zinc-100 dark:border-zinc-800 dark:text-zinc-300 dark:hover:bg-zinc-800"
                    >
                      <ScrollText className="h-3 w-3" />
                      Logs
                    </button>
                  </div>

                  {/* Desktop-only Host Editor Launchers */}
                  {!readOnly && running && capabilities.canLaunchHostEditors ? (
                    <div className="flex items-center gap-1.5">
                      <button
                        type="button"
                        disabled={busy}
                        onClick={() => void handleLaunchEditor(ws.name, "vscode")}
                        className="inline-flex items-center gap-1 rounded-lg border border-sky-500/30 bg-sky-500/10 px-2.5 py-1.5 text-xs font-medium text-sky-700 transition hover:bg-sky-500/20 disabled:opacity-50 dark:text-sky-300"
                      >
                        <Code className="h-3 w-3" />
                        VS Code
                      </button>
                      <button
                        type="button"
                        disabled={busy}
                        onClick={() => void handleLaunchEditor(ws.name, "zed")}
                        className="inline-flex items-center gap-1 rounded-lg border border-sky-500/30 bg-sky-500/10 px-2.5 py-1.5 text-xs font-medium text-sky-700 transition hover:bg-sky-500/20 disabled:opacity-50 dark:text-sky-300"
                      >
                        <Code className="h-3 w-3" />
                        Zed
                      </button>
                    </div>
                  ) : null}
                </div>
              </article>
            );
          })}
        </div>
      )}

      <ConfirmDialog
        open={confirmStopAll}
        title="Stop all running workspaces?"
        description={`This will stop all ${runningCount} running sandbox(es) and close their local port forwards.`}
        confirmLabel="Stop All"
        tone="danger"
        busy={stoppingAll}
        onConfirm={() => void handleStopAll()}
        onCancel={() => setConfirmStopAll(false)}
      />

      <ActionOutputModal
        open={streamModal.open}
        workspaceName={streamModal.workspace}
        action={streamModal.action}
        onClose={() => setStreamModal({ open: false, workspace: "", action: null })}
        onCompleted={() => void loadData(true)}
      />
    </div>
  );
}
