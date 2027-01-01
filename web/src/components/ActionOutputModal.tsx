import { CheckCircle2, Copy, Loader2, Terminal, X, XCircle } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { streamWorkspaceAction } from "../api/sse";
import type { WorkspaceAction } from "../api/types";
import { useToast } from "../context/ToastContext";

interface OutputLine {
  id: number;
  text: string;
}

export interface ActionOutputModalProps {
  open: boolean;
  workspaceName: string;
  action: WorkspaceAction | null;
  onClose: () => void;
  onCompleted?: (ok: boolean) => void;
}

type StreamPhase = "running" | "success" | "error";

const ACTION_TITLES: Record<WorkspaceAction, string> = {
  start: "Starting Workspace",
  stop: "Stopping Workspace",
  restart: "Restarting Workspace",
  rebuild: "Rebuilding Workspace",
};

export function ActionOutputModal({
  open,
  workspaceName,
  action,
  onClose,
  onCompleted,
}: ActionOutputModalProps) {
  const { pushToast } = useToast();
  const [lines, setLines] = useState<OutputLine[]>([]);
  const [phase, setPhase] = useState<StreamPhase>("running");
  const [summary, setSummary] = useState<string>("");
  const lineIdRef = useRef(1);
  const logEndRef = useRef<HTMLDivElement | null>(null);
  const onCompletedRef = useRef(onCompleted);

  useEffect(() => {
    onCompletedRef.current = onCompleted;
  }, [onCompleted]);

  useEffect(() => {
    if (!open || !action || !workspaceName) {
      return;
    }

    const controller = new AbortController();
    setLines([]);
    setPhase("running");
    setSummary("");

    const appendLine = (text: string) => {
      const id = lineIdRef.current++;
      setLines((prev) => [...prev, { id, text }]);
    };

    void (async () => {
      try {
        await streamWorkspaceAction(
          workspaceName,
          action,
          {
            onLog: appendLine,
            onDone: (result) => {
              const ok = result.ok ?? result.status !== "error";
              setPhase(ok ? "success" : "error");
              setSummary(result.message || `${action} finished`);
              onCompletedRef.current?.(ok);
            },
            onError: (message) => {
              setPhase("error");
              setSummary(message);
              appendLine(`ERROR: ${message}`);
              onCompletedRef.current?.(false);
            },
          },
          controller.signal,
        );
      } catch (err) {
        if (controller.signal.aborted) {
          return;
        }
        const message = err instanceof Error ? err.message : "Action failed";
        setPhase("error");
        setSummary(message);
        appendLine(`ERROR: ${message}`);
        onCompletedRef.current?.(false);
      }
    })();

    return () => {
      controller.abort();
    };
  }, [open, workspaceName, action]);

  useEffect(() => {
    if (lines.length > 0) {
      logEndRef.current?.scrollIntoView({ behavior: "smooth", block: "end" });
    }
  }, [lines.length]);

  if (!open || !action) {
    return null;
  }

  const handleCopy = async () => {
    try {
      const text = lines.map((item) => item.text).join("\n");
      await navigator.clipboard.writeText(text || summary);
      pushToast("Output copied to clipboard", "success");
    } catch {
      pushToast("Unable to copy output", "error");
    }
  };

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center p-3 sm:p-6">
      <button
        type="button"
        aria-label="Close action output dialog"
        onClick={onClose}
        className="fixed inset-0 bg-black/70 backdrop-blur-xs"
      />
      <div
        role="dialog"
        aria-modal="true"
        aria-labelledby="action-output-title"
        className="relative z-10 flex max-h-[85vh] w-full max-w-3xl flex-col overflow-hidden rounded-2xl border border-zinc-200 bg-white shadow-2xl dark:border-zinc-800 dark:bg-zinc-900"
      >
        <div className="flex items-center justify-between border-b border-zinc-200 px-5 py-3.5 dark:border-zinc-800">
          <div className="flex items-center gap-2.5">
            <div className="flex h-8 w-8 items-center justify-center rounded-lg bg-sky-500/15 text-sky-500">
              <Terminal className="h-4 w-4" />
            </div>
            <div>
              <h2
                id="action-output-title"
                className="text-sm font-semibold text-zinc-900 dark:text-zinc-100"
              >
                {ACTION_TITLES[action]}
              </h2>
              <p className="font-mono text-xs text-zinc-500 dark:text-zinc-400">
                {workspaceName}
              </p>
            </div>
          </div>

          <div className="flex items-center gap-2">
            {phase === "running" ? (
              <span className="inline-flex items-center gap-1.5 rounded-full bg-sky-500/10 px-2.5 py-1 text-xs font-medium text-sky-600 dark:text-sky-400">
                <Loader2 className="h-3.5 w-3.5 animate-spin" />
                Streaming
              </span>
            ) : phase === "success" ? (
              <span className="inline-flex items-center gap-1.5 rounded-full bg-emerald-500/10 px-2.5 py-1 text-xs font-medium text-emerald-600 dark:text-emerald-400">
                <CheckCircle2 className="h-3.5 w-3.5" />
                Completed
              </span>
            ) : (
              <span className="inline-flex items-center gap-1.5 rounded-full bg-rose-500/10 px-2.5 py-1 text-xs font-medium text-rose-600 dark:text-rose-400">
                <XCircle className="h-3.5 w-3.5" />
                Failed
              </span>
            )}
            <button
              type="button"
              onClick={onClose}
              aria-label="Close modal"
              className="rounded-lg p-1.5 text-zinc-400 hover:bg-zinc-100 hover:text-zinc-700 dark:hover:bg-zinc-800 dark:hover:text-zinc-200"
            >
              <X className="h-4 w-4" />
            </button>
          </div>
        </div>

        <div className="min-h-[260px] flex-1 overflow-y-auto bg-zinc-950 p-4 font-mono text-xs leading-relaxed text-zinc-200">
          {lines.length === 0 ? (
            <div className="flex items-center gap-2 text-zinc-500">
              {phase === "running" ? (
                <>
                  <Loader2 className="h-3.5 w-3.5 animate-spin" />
                  <span>Waiting for output stream…</span>
                </>
              ) : (
                <span>{summary || "No console output emitted."}</span>
              )}
            </div>
          ) : (
            lines.map((line) => (
              <div key={line.id} className="break-words whitespace-pre-wrap">
                {line.text}
              </div>
            ))
          )}
          <div ref={logEndRef} />
        </div>

        <div className="flex flex-wrap items-center justify-between gap-2 border-t border-zinc-200 bg-zinc-50 px-5 py-3 dark:border-zinc-800 dark:bg-zinc-900/80">
          <p className="truncate text-xs text-zinc-600 dark:text-zinc-400">
            {summary || (phase === "running" ? "Running command on host…" : "")}
          </p>
          <div className="flex items-center gap-2">
            <button
              type="button"
              onClick={() => void handleCopy()}
              className="inline-flex items-center gap-1.5 rounded-lg border border-zinc-300 bg-white px-3 py-1.5 text-xs font-medium text-zinc-700 hover:bg-zinc-100 dark:border-zinc-700 dark:bg-zinc-800 dark:text-zinc-200 dark:hover:bg-zinc-700"
            >
              <Copy className="h-3.5 w-3.5" />
              Copy
            </button>
            <button
              type="button"
              onClick={onClose}
              className="rounded-lg bg-zinc-900 px-3.5 py-1.5 text-xs font-medium text-white hover:bg-zinc-800 dark:bg-zinc-100 dark:text-zinc-900 dark:hover:bg-white"
            >
              {phase === "running" ? "Close & Detach" : "Done"}
            </button>
          </div>
        </div>
      </div>
    </div>
  );
}
