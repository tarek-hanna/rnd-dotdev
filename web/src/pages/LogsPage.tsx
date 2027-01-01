import {
  AlertCircle,
  Copy,
  Loader2,
  Pause,
  Play,
  Radio,
  Search,
  Terminal,
  Trash2,
} from "lucide-react";
import { useEffect, useMemo, useRef, useState } from "react";
import { api } from "../api/client";
import { subscribeLogStream } from "../api/sse";
import type { LogLevel, LogSource, WorkspaceSummary } from "../api/types";
import { useRouter } from "../context/RouterContext";
import { useToast } from "../context/ToastContext";

interface LogEntry {
  id: number;
  line: string;
}

const MAX_LOG_ENTRIES = 2000;

function getLineClass(line: string): string {
  if (/\b(error|fatal|panic|denied|blocked)\b/i.test(line)) {
    return "text-rose-300";
  }
  if (/\b(warn|warning)\b/i.test(line)) {
    return "text-amber-300";
  }
  return "text-zinc-200";
}

export function LogsPage() {
  const { search } = useRouter();
  const { pushToast } = useToast();

  const initialWorkspace = useMemo(() => {
    const params = new URLSearchParams(search);
    return params.get("workspace")?.trim() ?? "";
  }, [search]);

  const [workspaces, setWorkspaces] = useState<WorkspaceSummary[]>([]);
  const [loadingWorkspaces, setLoadingWorkspaces] = useState<boolean>(true);
  const [workspacesError, setWorkspacesError] = useState<string>("");
  const [workspace, setWorkspace] = useState<string>(initialWorkspace);
  const [source, setSource] = useState<LogSource>("all");
  const [level, setLevel] = useState<LogLevel>("");
  const [lines, setLines] = useState<number>(100);
  const [query, setQuery] = useState<string>("");
  const [paused, setPaused] = useState<boolean>(false);
  const [autoScroll, setAutoScroll] = useState<boolean>(true);

  const [entries, setEntries] = useState<LogEntry[]>([]);
  const [connected, setConnected] = useState<boolean>(false);
  const [streamError, setStreamError] = useState<string>("");

  const nextIdRef = useRef(1);
  const bottomRef = useRef<HTMLDivElement | null>(null);

  useEffect(() => {
    if (initialWorkspace) {
      setWorkspace(initialWorkspace);
    }
  }, [initialWorkspace]);

  useEffect(() => {
    const controller = new AbortController();
    setLoadingWorkspaces(true);
    setWorkspacesError("");
    void api
      .listWorkspaces(controller.signal)
      .then((res) => {
        const list = res.workspaces ?? [];
        setWorkspaces(list);
        setWorkspace((current) => {
          if (current && list.some((ws) => ws.name === current)) {
            return current;
          }
          return list[0]?.name ?? "";
        });
      })
      .catch((err) => {
        if (controller.signal.aborted) {
          return;
        }
        setWorkspacesError(err instanceof Error ? err.message : "Failed to load workspaces");
      })
      .finally(() => {
        if (!controller.signal.aborted) {
          setLoadingWorkspaces(false);
        }
      });
    return () => controller.abort();
  }, []);

  useEffect(() => {
    const trimmedWorkspace = workspace.trim();
    if (paused || trimmedWorkspace.length === 0) {
      setConnected(false);
      if (trimmedWorkspace.length === 0) {
        setEntries([]);
        setStreamError("");
      }
      return;
    }

    setEntries([]);
    setStreamError("");
    setConnected(false);

    const unsubscribe = subscribeLogStream(
      { workspace: trimmedWorkspace, source, level, lines },
      {
        onOpen: () => {
          setConnected(true);
          setStreamError("");
        },
        onLog: (line) => {
          setConnected(true);
          const id = nextIdRef.current++;
          setEntries((prev) => {
            const next = [...prev, { id, line }];
            return next.length > MAX_LOG_ENTRIES
              ? next.slice(next.length - MAX_LOG_ENTRIES)
              : next;
          });
        },
        onError: (message) => {
          setConnected(false);
          setStreamError(message);
        },
      },
    );

    return () => {
      unsubscribe();
    };
  }, [workspace, source, level, lines, paused]);

  const filteredEntries = useMemo(() => {
    const needle = query.trim().toLowerCase();
    if (!needle) {
      return entries;
    }
    return entries.filter((entry) => entry.line.toLowerCase().includes(needle));
  }, [entries, query]);

  const latestFilteredId = filteredEntries.at(-1)?.id ?? 0;

  useEffect(() => {
    if (autoScroll && !paused && latestFilteredId > 0) {
      bottomRef.current?.scrollIntoView({ behavior: "auto", block: "end" });
    }
  }, [latestFilteredId, autoScroll, paused]);

  const handleCopy = async () => {
    try {
      const content = filteredEntries.map((item) => item.line).join("\n");
      await navigator.clipboard.writeText(content);
      pushToast(`Copied ${filteredEntries.length} log line(s)`, "success");
    } catch {
      pushToast("Unable to copy logs", "error");
    }
  };

  const hasWorkspace = workspace.trim().length > 0;
  const workspaceOptions = useMemo(() => {
    if (workspaces.length > 0) {
      return workspaces.map((ws) => ws.name);
    }
    return hasWorkspace ? [workspace] : [];
  }, [workspaces, hasWorkspace, workspace]);

  return (
    <div className="flex h-[calc(100vh-8.5rem)] flex-col gap-4 md:h-[calc(100vh-3rem)]">
      {/* Header */}
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <h1 className="text-2xl font-semibold tracking-tight">Live Logs</h1>
          <p className="mt-0.5 text-sm text-zinc-600 dark:text-zinc-400">
            Real-time OpenShell gateway and sandbox log stream.
          </p>
        </div>

        {hasWorkspace ? (
          <div className="flex items-center gap-2">
            <span
              className={`inline-flex items-center gap-1.5 rounded-full border px-2.5 py-1 text-xs font-medium ${
                paused
                  ? "border-amber-500/30 bg-amber-500/10 text-amber-600 dark:text-amber-300"
                  : connected
                    ? "border-emerald-500/30 bg-emerald-500/10 text-emerald-600 dark:text-emerald-300"
                    : "border-zinc-300 bg-zinc-100 text-zinc-600 dark:border-zinc-700 dark:bg-zinc-800 dark:text-zinc-300"
              }`}
            >
              <Radio className={`h-3.5 w-3.5 ${connected && !paused ? "animate-pulse" : ""}`} />
              {paused ? "Paused" : connected ? "Streaming" : "Connecting…"}
            </span>
          </div>
        ) : null}
      </div>

      {loadingWorkspaces && !hasWorkspace ? (
        <div className="flex flex-col items-center justify-center rounded-2xl border border-zinc-200 bg-white py-16 dark:border-zinc-800 dark:bg-zinc-900/50">
          <Loader2 className="h-6 w-6 animate-spin text-sky-500" />
          <p className="mt-3 text-sm text-zinc-500">Loading workspaces…</p>
        </div>
      ) : workspacesError && !hasWorkspace ? (
        <div
          role="alert"
          className="rounded-2xl border border-rose-500/30 bg-rose-500/10 p-5 text-sm text-rose-700 dark:text-rose-200"
        >
          <p className="font-medium">Could not load workspaces</p>
          <p className="mt-1 opacity-90">{workspacesError}</p>
        </div>
      ) : !hasWorkspace ? (
        <div className="rounded-2xl border border-dashed border-zinc-300 bg-white px-6 py-14 text-center dark:border-zinc-800 dark:bg-zinc-900/40">
          <Terminal className="mx-auto h-8 w-8 text-zinc-400" />
          <h2 className="mt-3 text-base font-semibold">No workspaces tracked yet</h2>
          <p className="mx-auto mt-1 max-w-md text-sm text-zinc-500 dark:text-zinc-400">
            Run <code className="font-mono">dotdev start</code> inside a project directory to spin
            up an OpenShell sandbox and stream live logs here.
          </p>
        </div>
      ) : (
        <>
          {/* Filters Toolbar */}
          <div className="grid grid-cols-1 gap-2 rounded-2xl border border-zinc-200 bg-white p-3 sm:grid-cols-2 lg:grid-cols-6 dark:border-zinc-800 dark:bg-zinc-900/75">
            <select
              aria-label="Workspace filter"
              value={workspace}
              onChange={(event) => setWorkspace(event.target.value)}
              className="rounded-xl border border-zinc-300 bg-zinc-50 px-3 py-2 text-xs font-medium text-zinc-800 focus:border-sky-500 focus:outline-none dark:border-zinc-700 dark:bg-zinc-950 dark:text-zinc-100"
            >
              {workspaceOptions.map((name) => (
                <option key={name} value={name}>
                  {name}
                </option>
              ))}
            </select>

            <select
              aria-label="Log source filter"
              value={source}
              onChange={(event) => setSource(event.target.value as LogSource)}
              className="rounded-xl border border-zinc-300 bg-zinc-50 px-3 py-2 text-xs font-medium text-zinc-800 focus:border-sky-500 focus:outline-none dark:border-zinc-700 dark:bg-zinc-950 dark:text-zinc-100"
            >
              <option value="all">Source: All</option>
              <option value="gateway">Source: Gateway</option>
              <option value="sandbox">Source: Sandbox</option>
            </select>

            <select
              aria-label="Log level filter"
              value={level}
              onChange={(event) => setLevel(event.target.value as LogLevel)}
              className="rounded-xl border border-zinc-300 bg-zinc-50 px-3 py-2 text-xs font-medium text-zinc-800 focus:border-sky-500 focus:outline-none dark:border-zinc-700 dark:bg-zinc-950 dark:text-zinc-100"
            >
              <option value="">Level: Any</option>
              <option value="error">Error</option>
              <option value="warn">Warn</option>
              <option value="info">Info</option>
              <option value="debug">Debug</option>
            </select>

            <select
              aria-label="Initial tail lines"
              value={lines}
              onChange={(event) => setLines(Number(event.target.value))}
              className="rounded-xl border border-zinc-300 bg-zinc-50 px-3 py-2 text-xs font-medium text-zinc-800 focus:border-sky-500 focus:outline-none dark:border-zinc-700 dark:bg-zinc-950 dark:text-zinc-100"
            >
              <option value={50}>Tail 50 lines</option>
              <option value={100}>Tail 100 lines</option>
              <option value={250}>Tail 250 lines</option>
              <option value={500}>Tail 500 lines</option>
            </select>

            <div className="relative sm:col-span-2">
              <Search className="pointer-events-none absolute top-1/2 left-3 h-3.5 w-3.5 -translate-y-1/2 text-zinc-400" />
              <input
                type="search"
                aria-label="Filter log lines"
                placeholder="Search log output…"
                value={query}
                onChange={(event) => setQuery(event.target.value)}
                className="w-full rounded-xl border border-zinc-300 bg-zinc-50 py-2 pr-3 pl-8 text-xs text-zinc-900 placeholder:text-zinc-400 focus:border-sky-500 focus:outline-none dark:border-zinc-700 dark:bg-zinc-950 dark:text-zinc-100"
              />
            </div>
          </div>

          {/* Action Bar */}
          <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
            <div className="flex flex-wrap items-center gap-2">
              <button
                type="button"
                onClick={() => setPaused((prev) => !prev)}
                className="inline-flex items-center gap-1.5 rounded-lg border border-zinc-300 bg-white px-3 py-1.5 font-medium text-zinc-700 hover:bg-zinc-50 dark:border-zinc-700 dark:bg-zinc-900 dark:text-zinc-200 dark:hover:bg-zinc-800"
              >
                {paused ? <Play className="h-3.5 w-3.5" /> : <Pause className="h-3.5 w-3.5" />}
                {paused ? "Resume" : "Pause"}
              </button>

              <button
                type="button"
                onClick={() => setEntries([])}
                className="inline-flex items-center gap-1.5 rounded-lg border border-zinc-300 bg-white px-3 py-1.5 font-medium text-zinc-700 hover:bg-zinc-50 dark:border-zinc-700 dark:bg-zinc-900 dark:text-zinc-200 dark:hover:bg-zinc-800"
              >
                <Trash2 className="h-3.5 w-3.5" />
                Clear
              </button>

              <button
                type="button"
                onClick={() => void handleCopy()}
                disabled={filteredEntries.length === 0}
                className="inline-flex items-center gap-1.5 rounded-lg border border-zinc-300 bg-white px-3 py-1.5 font-medium text-zinc-700 hover:bg-zinc-50 disabled:opacity-50 dark:border-zinc-700 dark:bg-zinc-900 dark:text-zinc-200 dark:hover:bg-zinc-800"
              >
                <Copy className="h-3.5 w-3.5" />
                Copy
              </button>

              <label
                htmlFor="logs-auto-scroll"
                className="ml-1 inline-flex cursor-pointer items-center gap-1.5 text-zinc-600 dark:text-zinc-400"
              >
                <input
                  id="logs-auto-scroll"
                  type="checkbox"
                  checked={autoScroll}
                  onChange={(event) => setAutoScroll(event.target.checked)}
                  className="rounded border-zinc-400 text-sky-600 focus:ring-sky-500"
                />
                Auto-scroll
              </label>
            </div>

            <span className="font-mono text-zinc-500">
              {filteredEntries.length} / {entries.length} lines
            </span>
          </div>

          {streamError ? (
            <div
              role="alert"
              className="flex items-center gap-2 rounded-xl border border-rose-500/30 bg-rose-500/10 px-3.5 py-2.5 text-xs text-rose-700 dark:text-rose-200"
            >
              <AlertCircle className="h-4 w-4 shrink-0" />
              <span>{streamError}</span>
            </div>
          ) : null}

          {/* Log Console */}
          <div className="min-h-0 flex-1 overflow-y-auto rounded-2xl border border-zinc-800 bg-zinc-950 p-4 font-mono text-xs leading-relaxed">
            {filteredEntries.length === 0 ? (
              <div className="text-zinc-500">
                {paused
                  ? "Stream paused. Click Resume to continue receiving log lines."
                  : query.trim().length > 0
                    ? "No log lines match your search filter."
                    : "Waiting for log entries…"}
              </div>
            ) : (
              filteredEntries.map((entry) => (
                <div
                  key={entry.id}
                  className={`break-words whitespace-pre-wrap py-0.5 ${getLineClass(entry.line)}`}
                >
                  {entry.line}
                </div>
              ))
            )}
            <div ref={bottomRef} />
          </div>
        </>
      )}
    </div>
  );
}
