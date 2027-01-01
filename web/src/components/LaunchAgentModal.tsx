import { Bot, Loader2, ShieldAlert, X } from "lucide-react";
import { type FormEvent, type KeyboardEvent, useEffect, useRef, useState } from "react";
import { api } from "../api/client";
import type { AgentKind, AgentSessionDetail, WorkspaceSummary } from "../api/types";
import { useToast } from "../context/ToastContext";
import { AGENT_KINDS, AGENT_META } from "../utils/agentFormat";
import { ModalDialog } from "./ModalDialog";

export interface LaunchAgentModalProps {
  open: boolean;
  onClose: () => void;
  workspaces: WorkspaceSummary[];
  initialWorkspace?: string;
  initialAgent?: AgentKind;
  onCreated: (session: AgentSessionDetail) => void;
}

function defaultWorkdir(workspace: string): string {
  return workspace ? `/workspace/projects/${workspace}` : "/workspace/projects";
}

function pickInitialWorkspace(workspaces: WorkspaceSummary[], initialWorkspace?: string): string {
  if (initialWorkspace) {
    return initialWorkspace;
  }
  const running = workspaces.find((ws) => {
    const s = ws.status.trim().toLowerCase();
    return s === "running" || s === "ready";
  });
  return running?.name ?? workspaces[0]?.name ?? "";
}

export function LaunchAgentModal({
  open,
  onClose,
  workspaces,
  initialWorkspace,
  initialAgent = "opencode",
  onCreated,
}: LaunchAgentModalProps) {
  const { pushToast } = useToast();

  const [workspace, setWorkspace] = useState<string>(() =>
    pickInitialWorkspace(workspaces, initialWorkspace),
  );
  const [agent, setAgent] = useState<AgentKind>(initialAgent);
  const [title, setTitle] = useState<string>("");
  const [workdir, setWorkdir] = useState<string>(() =>
    defaultWorkdir(pickInitialWorkspace(workspaces, initialWorkspace)),
  );
  const [workdirTouched, setWorkdirTouched] = useState<boolean>(false);
  const [prompt, setPrompt] = useState<string>("");
  const [autoApprove, setAutoApprove] = useState<boolean>(false);
  const [submitting, setSubmitting] = useState<boolean>(false);
  const [error, setError] = useState<string>("");
  const wasOpenRef = useRef<boolean>(false);

  useEffect(() => {
    const wasOpen = wasOpenRef.current;
    wasOpenRef.current = open;

    if (!open) {
      return;
    }

    if (!wasOpen) {
      const nextWs = pickInitialWorkspace(workspaces, initialWorkspace);
      setWorkspace(nextWs);
      setAgent(initialAgent);
      setTitle("");
      setWorkdir(defaultWorkdir(nextWs));
      setWorkdirTouched(false);
      setPrompt("");
      setAutoApprove(false);
      setError("");
      return;
    }

    if (!workspace && workspaces.length > 0) {
      const nextWs = pickInitialWorkspace(workspaces, initialWorkspace);
      if (nextWs) {
        setWorkspace(nextWs);
        if (!workdirTouched) {
          setWorkdir(defaultWorkdir(nextWs));
        }
      }
    }
  }, [open, workspaces, initialWorkspace, initialAgent, workspace, workdirTouched]);

  const handleWorkspaceChange = (nextWorkspace: string) => {
    setWorkspace(nextWorkspace);
    if (!workdirTouched) {
      setWorkdir(defaultWorkdir(nextWorkspace));
    }
  };

  const submitSession = async () => {
    if (!workspace.trim()) {
      setError("Select a workspace before launching an agent session.");
      return;
    }
    setSubmitting(true);
    setError("");
    try {
      const created = await api.createAgentSession(workspace.trim(), {
        agent,
        title: title.trim() || undefined,
        workdir: workdir.trim() || undefined,
        prompt: prompt.trim() || undefined,
        autoApprove,
      });
      pushToast(`Launched ${AGENT_META[agent].label} session in ${workspace}`, "success");
      onCreated(created);
    } catch (err) {
      const message = err instanceof Error ? err.message : "Failed to launch agent session";
      setError(message);
      pushToast(message, "error");
    } finally {
      setSubmitting(false);
    }
  };

  const handleSubmit = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    void submitSession();
  };

  const handlePromptKeyDown = (event: KeyboardEvent<HTMLTextAreaElement>) => {
    if ((event.metaKey || event.ctrlKey) && event.key === "Enter" && !submitting) {
      event.preventDefault();
      void submitSession();
    }
  };

  const hasWorkspaceOption =
    workspace.length > 0 && !workspaces.some((ws) => ws.name === workspace);

  return (
    <ModalDialog
      open={open}
      onClose={onClose}
      labelledBy="launch-agent-modal-title"
      disableClose={submitting}
      maxWidthClassName="max-w-lg"
    >
      <form
        onSubmit={handleSubmit}
        className="w-full rounded-2xl border border-zinc-200 bg-white p-5 shadow-2xl dark:border-zinc-800 dark:bg-zinc-900"
      >
        <div className="flex items-start justify-between gap-3">
          <div className="flex items-center gap-2.5">
            <div className="flex h-9 w-9 shrink-0 items-center justify-center rounded-xl bg-sky-500/15 text-sky-600 dark:text-sky-400">
              <Bot className="h-5 w-5" />
            </div>
            <div>
              <h2
                id="launch-agent-modal-title"
                className="text-base font-semibold text-zinc-900 dark:text-zinc-100"
              >
                New Agent Session
              </h2>
              <p className="text-xs text-zinc-500 dark:text-zinc-400">
                Launch an ACP coding agent inside an OpenShell workspace.
              </p>
            </div>
          </div>

          <button
            type="button"
            onClick={onClose}
            disabled={submitting}
            aria-label="Close"
            className="rounded-lg p-1 text-zinc-400 hover:bg-zinc-100 hover:text-zinc-700 disabled:opacity-50 dark:hover:bg-zinc-800 dark:hover:text-zinc-200"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        <div className="mt-5 space-y-4">
          {/* Workspace Selector */}
          <div>
            <label
              htmlFor="launch-agent-workspace"
              className="block text-xs font-medium text-zinc-700 dark:text-zinc-300"
            >
              Workspace
            </label>
            <select
              id="launch-agent-workspace"
              value={workspace}
              onChange={(event) => handleWorkspaceChange(event.target.value)}
              disabled={submitting}
              className="mt-1.5 w-full rounded-xl border border-zinc-300 bg-zinc-50 px-3 py-2 text-sm text-zinc-900 focus:border-sky-500 focus:outline-none dark:border-zinc-700 dark:bg-zinc-950 dark:text-zinc-100"
            >
              {workspaces.length === 0 && !hasWorkspaceOption ? (
                <option value="">No workspaces available</option>
              ) : null}
              {hasWorkspaceOption ? <option value={workspace}>{workspace}</option> : null}
              {workspaces.map((ws) => (
                <option key={ws.name} value={ws.name}>
                  {ws.name} ({ws.status})
                </option>
              ))}
            </select>
          </div>

          {/* Agent Picker */}
          <fieldset>
            <legend className="text-xs font-medium text-zinc-700 dark:text-zinc-300">Agent</legend>
            <div className="mt-1.5 grid grid-cols-3 gap-2">
              {AGENT_KINDS.map((kind) => {
                const meta = AGENT_META[kind];
                const selected = agent === kind;
                return (
                  <button
                    key={kind}
                    type="button"
                    disabled={submitting}
                    onClick={() => setAgent(kind)}
                    aria-pressed={selected}
                    className={`flex flex-col items-start rounded-xl border px-3 py-2.5 text-left transition ${
                      selected
                        ? `${meta.badgeClass} ring-2 ring-current/30`
                        : "border-zinc-200 bg-zinc-50 text-zinc-700 hover:border-zinc-300 dark:border-zinc-800 dark:bg-zinc-950/70 dark:text-zinc-300 dark:hover:border-zinc-700"
                    }`}
                  >
                    <span className="flex items-center gap-1.5 text-xs font-semibold">
                      <span className={`h-2 w-2 rounded-full ${meta.dotClass}`} />
                      {meta.label}
                    </span>
                    <span className="mt-1 font-mono text-[10px] opacity-75">{kind}</span>
                  </button>
                );
              })}
            </div>
          </fieldset>

          {/* Optional Title & Workdir */}
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <div>
              <label
                htmlFor="launch-agent-title"
                className="block text-xs font-medium text-zinc-700 dark:text-zinc-300"
              >
                Title <span className="text-zinc-400">(optional)</span>
              </label>
              <input
                id="launch-agent-title"
                type="text"
                placeholder="e.g. Fix flaky auth test"
                value={title}
                onChange={(event) => setTitle(event.target.value)}
                disabled={submitting}
                className="mt-1.5 w-full rounded-xl border border-zinc-300 bg-zinc-50 px-3 py-2 text-xs text-zinc-900 placeholder:text-zinc-400 focus:border-sky-500 focus:outline-none dark:border-zinc-700 dark:bg-zinc-950 dark:text-zinc-100"
              />
            </div>

            <div>
              <label
                htmlFor="launch-agent-workdir"
                className="block text-xs font-medium text-zinc-700 dark:text-zinc-300"
              >
                Working Directory
              </label>
              <input
                id="launch-agent-workdir"
                type="text"
                placeholder="/workspace/projects/app"
                value={workdir}
                onChange={(event) => {
                  setWorkdir(event.target.value);
                  setWorkdirTouched(true);
                }}
                disabled={submitting}
                className="mt-1.5 w-full rounded-xl border border-zinc-300 bg-zinc-50 px-3 py-2 font-mono text-xs text-zinc-900 placeholder:text-zinc-400 focus:border-sky-500 focus:outline-none dark:border-zinc-700 dark:bg-zinc-950 dark:text-zinc-100"
              />
            </div>
          </div>

          {/* Initial Prompt */}
          <div>
            <label
              htmlFor="launch-agent-prompt"
              className="block text-xs font-medium text-zinc-700 dark:text-zinc-300"
            >
              Initial Prompt <span className="text-zinc-400">(optional)</span>
            </label>
            <textarea
              id="launch-agent-prompt"
              rows={3}
              placeholder="Describe the task to start immediately, or leave empty to open an idle session…"
              value={prompt}
              onChange={(event) => setPrompt(event.target.value)}
              onKeyDown={handlePromptKeyDown}
              disabled={submitting}
              className="mt-1.5 w-full resize-y rounded-xl border border-zinc-300 bg-zinc-50 px-3 py-2 text-xs text-zinc-900 placeholder:text-zinc-400 focus:border-sky-500 focus:outline-none dark:border-zinc-700 dark:bg-zinc-950 dark:text-zinc-100"
            />
          </div>

          {/* Auto-Approve Toggle */}
          <label className="flex cursor-pointer items-start gap-2.5 rounded-xl border border-zinc-200 bg-zinc-50 p-3 dark:border-zinc-800 dark:bg-zinc-950/60">
            <input
              type="checkbox"
              checked={autoApprove}
              onChange={(event) => setAutoApprove(event.target.checked)}
              disabled={submitting}
              className="mt-0.5 h-4 w-4 rounded border-zinc-300 text-sky-600 focus:ring-sky-500"
            />
            <span className="flex-1 text-xs">
              <span className="flex items-center gap-1.5 font-medium text-zinc-800 dark:text-zinc-200">
                <ShieldAlert className="h-3.5 w-3.5 text-amber-500" />
                Auto-approve tool requests
              </span>
              <span className="mt-0.5 block text-[11px] text-zinc-500 dark:text-zinc-400">
                Automatically allow sandbox file edits and command executions without pausing for
                manual confirmation.
              </span>
            </span>
          </label>

          {error ? (
            <div className="rounded-xl border border-rose-500/30 bg-rose-500/10 px-3 py-2 text-xs text-rose-700 dark:text-rose-200">
              {error}
            </div>
          ) : null}
        </div>

        <div className="mt-5 flex items-center justify-end gap-2">
          <button
            type="button"
            onClick={onClose}
            disabled={submitting}
            className="rounded-xl border border-zinc-300 bg-white px-3.5 py-2 text-xs font-medium text-zinc-700 transition hover:bg-zinc-50 disabled:opacity-50 dark:border-zinc-700 dark:bg-zinc-800 dark:text-zinc-200 dark:hover:bg-zinc-700"
          >
            Cancel
          </button>
          <button
            type="submit"
            disabled={submitting || !workspace.trim()}
            className="inline-flex items-center gap-1.5 rounded-xl bg-sky-600 px-4 py-2 text-xs font-medium text-white transition hover:bg-sky-500 disabled:opacity-50"
          >
            {submitting ? (
              <>
                <Loader2 className="h-3.5 w-3.5 animate-spin" />
                Launching…
              </>
            ) : (
              "Launch Session"
            )}
          </button>
        </div>
      </form>
    </ModalDialog>
  );
}
