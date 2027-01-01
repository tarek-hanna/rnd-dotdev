import { AlertTriangle, ArrowUpRight, Loader2, Play, RefreshCw, Terminal } from "lucide-react";
import { useCallback, useEffect, useRef, useState } from "react";
import { api } from "../api/client";
import type { AgentKind, AgentSessionDetail, DiscoveredAgentSession } from "../api/types";
import { useRouter } from "../context/RouterContext";
import { useToast } from "../context/ToastContext";
import { formatRelativeTime, getAgentLabel } from "../utils/agentFormat";
import { AgentBadge } from "./AgentBadge";

export interface DiscoveredSessionsPanelProps {
  workspace: string;
  agentFilter?: AgentKind | "all";
  readOnly: boolean;
  onResumed?: (detail: AgentSessionDetail) => void;
}

function truncateNativeId(id: string): string {
  if (id.length <= 14) {
    return id;
  }
  return `${id.slice(0, 12)}…`;
}

function isAbortError(err: unknown): boolean {
  return (
    (err instanceof DOMException && err.name === "AbortError") ||
    (typeof err === "object" &&
      err !== null &&
      "name" in err &&
      (err as { name?: unknown }).name === "AbortError")
  );
}

export function DiscoveredSessionsPanel({
  workspace,
  agentFilter = "all",
  readOnly,
  onResumed,
}: DiscoveredSessionsPanelProps) {
  const { navigate } = useRouter();
  const { pushToast } = useToast();

  const [sessions, setSessions] = useState<DiscoveredAgentSession[]>([]);
  const [agentErrors, setAgentErrors] = useState<Record<string, string>>({});
  const [loading, setLoading] = useState<boolean>(false);
  const [rescanning, setRescanning] = useState<boolean>(false);
  const [error, setError] = useState<string>("");
  const [resumingKeys, setResumingKeys] = useState<Record<string, boolean>>({});

  const abortRef = useRef<AbortController | null>(null);

  const scanSessions = useCallback(
    async (isRescan = false) => {
      abortRef.current?.abort();

      if (!workspace.trim()) {
        setSessions([]);
        setAgentErrors({});
        setError("");
        setLoading(false);
        setRescanning(false);
        return;
      }

      const controller = new AbortController();
      abortRef.current = controller;

      if (isRescan) {
        setRescanning(true);
      } else {
        setLoading(true);
      }
      setError("");

      try {
        const agentParam = agentFilter === "all" ? undefined : agentFilter;
        const res = await api.discoverWorkspaceAgents(workspace, agentParam, controller.signal);
        if (controller.signal.aborted) {
          return;
        }
        setSessions(res.sessions ?? []);
        setAgentErrors(res.errors ?? {});
      } catch (err) {
        if (isAbortError(err) || controller.signal.aborted) {
          return;
        }
        setError(err instanceof Error ? err.message : "Failed to discover CLI sessions");
      } finally {
        if (!controller.signal.aborted) {
          setLoading(false);
          setRescanning(false);
        }
      }
    },
    [workspace, agentFilter],
  );

  useEffect(() => {
    void scanSessions(false);
    return () => {
      abortRef.current?.abort();
    };
  }, [scanSessions]);

  const handleOpenTracked = (trackedId: string) => {
    navigate(
      `/workspaces/${encodeURIComponent(workspace)}/agents/${encodeURIComponent(trackedId)}`,
    );
  };

  const handleResume = async (item: DiscoveredAgentSession) => {
    const rowKey = `${item.agent}:${item.nativeSessionId}`;
    setResumingKeys((prev) => ({ ...prev, [rowKey]: true }));
    try {
      const detail = await api.createAgentSession(workspace, {
        agent: item.agent,
        resumeNativeId: item.nativeSessionId,
        workdir: item.workdir || undefined,
        title: item.title || undefined,
      });
      pushToast(`Resumed ${getAgentLabel(item.agent)} CLI session`, "success");
      onResumed?.(detail);
      navigate(
        `/workspaces/${encodeURIComponent(detail.workspace || workspace)}/agents/${encodeURIComponent(detail.id)}`,
      );
    } catch (err) {
      pushToast(err instanceof Error ? err.message : "Failed to resume CLI session in UI", "error");
    } finally {
      setResumingKeys((prev) => {
        const next = { ...prev };
        delete next[rowKey];
        return next;
      });
    }
  };

  const nonFatalErrors = Object.entries(agentErrors).filter(
    ([, message]) => typeof message === "string" && message.trim().length > 0,
  );

  if (!workspace.trim()) {
    return (
      <div className="rounded-xl border border-dashed border-zinc-300 bg-zinc-50/60 px-4 py-8 text-center dark:border-zinc-800 dark:bg-zinc-950/40">
        <Terminal className="mx-auto h-6 w-6 text-zinc-400" />
        <p className="mt-2 text-xs font-medium text-zinc-700 dark:text-zinc-300">
          Select a workspace to discover CLI sessions.
        </p>
      </div>
    );
  }

  return (
    <div className="space-y-3">
      {/* Toolbar */}
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-2 text-xs text-zinc-500 dark:text-zinc-400">
          <Terminal className="h-3.5 w-3.5 text-sky-500" />
          <span>
            Native CLI sessions in{" "}
            <span className="font-mono font-medium text-zinc-800 dark:text-zinc-200">
              {workspace}
            </span>
          </span>
          {!loading ? (
            <span className="rounded-full bg-zinc-100 px-2 py-0.5 font-mono text-[11px] text-zinc-600 dark:bg-zinc-800 dark:text-zinc-300">
              {sessions.length}
            </span>
          ) : null}
        </div>

        <button
          type="button"
          onClick={() => void scanSessions(true)}
          disabled={loading || rescanning}
          className="inline-flex items-center gap-1.5 rounded-xl border border-zinc-300 bg-white px-3 py-1.5 text-xs font-medium text-zinc-700 transition hover:bg-zinc-50 disabled:opacity-50 dark:border-zinc-700 dark:bg-zinc-900 dark:text-zinc-200 dark:hover:bg-zinc-800"
        >
          <RefreshCw className={`h-3.5 w-3.5 ${loading || rescanning ? "animate-spin" : ""}`} />
          Rescan
        </button>
      </div>

      {/* Non-fatal per-agent warnings */}
      {nonFatalErrors.length > 0 ? (
        <output className="flex items-start gap-2 rounded-xl border border-amber-500/30 bg-amber-500/10 px-3 py-2 text-xs text-amber-800 dark:border-amber-500/25 dark:text-amber-200">
          <AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0 text-amber-600 dark:text-amber-400" />
          <div className="min-w-0 space-y-0.5">
            {nonFatalErrors.map(([agent, message]) => (
              <div key={agent} className="leading-snug">
                <span className="font-semibold">{getAgentLabel(agent)}:</span>{" "}
                <span className="opacity-90">{message}</span>
              </div>
            ))}
          </div>
        </output>
      ) : null}

      {/* Main Content */}
      {loading ? (
        <div className="flex flex-col items-center justify-center rounded-xl border border-zinc-200 bg-zinc-50/50 py-10 dark:border-zinc-800 dark:bg-zinc-950/40">
          <Loader2 className="h-5 w-5 animate-spin text-sky-500" />
          <p className="mt-2 text-xs text-zinc-500 dark:text-zinc-400">
            Scanning CLI sessions in {workspace}…
          </p>
        </div>
      ) : error ? (
        <div className="rounded-xl border border-rose-500/30 bg-rose-500/10 px-4 py-3 text-xs text-rose-700 dark:text-rose-200">
          <p className="font-medium">Could not scan CLI sessions</p>
          <p className="mt-0.5 opacity-90">{error}</p>
        </div>
      ) : sessions.length === 0 ? (
        <div className="rounded-xl border border-dashed border-zinc-300 bg-zinc-50/50 px-4 py-10 text-center dark:border-zinc-800 dark:bg-zinc-950/40">
          <Terminal className="mx-auto h-7 w-7 text-zinc-400" />
          <p className="mt-2.5 text-sm font-semibold text-zinc-800 dark:text-zinc-200">
            No CLI sessions found in {workspace}
          </p>
          <p className="mx-auto mt-1 max-w-md text-xs text-zinc-500 dark:text-zinc-400">
            Sessions started directly in the container terminal with OpenCode, Agy, or Copilot will
            appear here so you can resume them in the web UI.
          </p>
        </div>
      ) : (
        <div className="divide-y divide-zinc-100 overflow-hidden rounded-xl border border-zinc-200 dark:divide-zinc-800 dark:border-zinc-800">
          {sessions.map((item) => {
            const rowKey = `${item.agent}:${item.nativeSessionId}`;
            const isResuming = Boolean(resumingKeys[rowKey]);
            return (
              <div
                key={rowKey}
                className="flex flex-col gap-2.5 bg-white px-3.5 py-3 transition hover:bg-zinc-50/80 sm:flex-row sm:items-center sm:justify-between dark:bg-zinc-900/60 dark:hover:bg-zinc-800/40"
              >
                <div className="min-w-0 flex-1 space-y-1">
                  <div className="flex flex-wrap items-center gap-2">
                    <AgentBadge agent={item.agent} />
                    <span
                      title={item.nativeSessionId}
                      className="rounded-md border border-zinc-200 bg-zinc-100 px-1.5 py-0.5 font-mono text-[11px] text-zinc-600 dark:border-zinc-700/80 dark:bg-zinc-800 dark:text-zinc-300"
                    >
                      {truncateNativeId(item.nativeSessionId)}
                    </span>
                    <span className="truncate text-xs font-semibold text-zinc-900 dark:text-zinc-100">
                      {item.title || "Untitled CLI session"}
                    </span>
                  </div>

                  <div className="flex flex-wrap items-center gap-x-2 gap-y-0.5 font-mono text-[11px] text-zinc-500 dark:text-zinc-400">
                    <span className="truncate">{item.workdir || "/workspace"}</span>
                    <span>·</span>
                    <span>{formatRelativeTime(item.updatedAt)}</span>
                  </div>
                </div>

                <div className="flex shrink-0 items-center justify-end gap-2">
                  {item.trackedId ? (
                    <button
                      type="button"
                      onClick={() => handleOpenTracked(item.trackedId as string)}
                      className="inline-flex items-center gap-1 rounded-xl border border-zinc-300 bg-white px-3 py-1.5 text-xs font-medium text-zinc-800 transition hover:bg-zinc-50 dark:border-zinc-700 dark:bg-zinc-900 dark:text-zinc-100 dark:hover:bg-zinc-800"
                    >
                      Open
                      <ArrowUpRight className="h-3.5 w-3.5" />
                    </button>
                  ) : !readOnly ? (
                    <button
                      type="button"
                      disabled={isResuming}
                      onClick={() => void handleResume(item)}
                      className="inline-flex items-center gap-1.5 rounded-xl bg-sky-600 px-3 py-1.5 text-xs font-medium text-white transition hover:bg-sky-500 disabled:opacity-60"
                    >
                      {isResuming ? (
                        <>
                          <Loader2 className="h-3.5 w-3.5 animate-spin" />
                          Resuming…
                        </>
                      ) : (
                        <>
                          <Play className="h-3 w-3" />
                          Resume in UI
                        </>
                      )}
                    </button>
                  ) : (
                    <span className="rounded-lg bg-zinc-100 px-2.5 py-1 text-[11px] font-medium text-zinc-500 dark:bg-zinc-800 dark:text-zinc-400">
                      Read-only
                    </span>
                  )}
                </div>
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}
