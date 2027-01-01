import type { AgentKind, AgentSessionStatus } from "../api/types";
import { AGENT_META } from "../utils/agentFormat";

export interface AgentBadgeProps {
  agent: AgentKind;
  size?: "sm" | "md";
}

export function AgentBadge({ agent, size = "sm" }: AgentBadgeProps) {
  const meta = AGENT_META[agent] ?? {
    kind: agent,
    label: agent,
    badgeClass:
      "border-zinc-300 bg-zinc-100 text-zinc-700 dark:border-zinc-700 dark:bg-zinc-800 dark:text-zinc-300",
    dotClass: "bg-zinc-400",
  };

  const sizeClass =
    size === "md" ? "px-2.5 py-1 text-xs gap-1.5" : "px-2 py-0.5 text-[11px] gap-1.5";

  return (
    <span
      data-agent={agent}
      className={`inline-flex shrink-0 items-center rounded-full border font-semibold tracking-wide ${sizeClass} ${meta.badgeClass}`}
    >
      <span className={`h-1.5 w-1.5 rounded-full ${meta.dotClass}`} aria-hidden="true" />
      <span>{meta.label}</span>
    </span>
  );
}

export interface AgentStatusBadgeProps {
  status: AgentSessionStatus;
  size?: "sm" | "md";
}

interface AgentStatusStyle {
  label: string;
  dotClass: string;
  badgeClass: string;
  pulse: boolean;
}

function getAgentStatusStyle(status: AgentSessionStatus): AgentStatusStyle {
  switch (status) {
    case "working":
      return {
        label: "Working",
        dotClass: "bg-sky-400",
        badgeClass: "border-sky-500/30 bg-sky-500/10 text-sky-700 dark:text-sky-300",
        pulse: true,
      };
    case "starting":
      return {
        label: "Starting",
        dotClass: "bg-amber-400",
        badgeClass: "border-amber-500/30 bg-amber-500/10 text-amber-700 dark:text-amber-300",
        pulse: true,
      };
    case "waiting_approval":
      return {
        label: "Needs Approval",
        dotClass: "bg-amber-400",
        badgeClass: "border-amber-500/40 bg-amber-500/15 text-amber-800 dark:text-amber-200",
        pulse: true,
      };
    case "waiting_input":
      return {
        label: "Needs Input",
        dotClass: "bg-amber-400",
        badgeClass: "border-amber-500/40 bg-amber-500/15 text-amber-800 dark:text-amber-200",
        pulse: true,
      };
    case "idle":
      return {
        label: "Idle",
        dotClass: "bg-emerald-400",
        badgeClass:
          "border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300",
        pulse: false,
      };
    case "failed":
      return {
        label: "Failed",
        dotClass: "bg-rose-400",
        badgeClass: "border-rose-500/30 bg-rose-500/10 text-rose-700 dark:text-rose-300",
        pulse: false,
      };
    case "archived":
      return {
        label: "Archived",
        dotClass: "bg-zinc-400 dark:bg-zinc-500",
        badgeClass:
          "border-zinc-300 bg-zinc-100 text-zinc-700 dark:border-zinc-700 dark:bg-zinc-800/80 dark:text-zinc-300",
        pulse: false,
      };
  }
}

export function AgentStatusBadge({ status, size = "sm" }: AgentStatusBadgeProps) {
  const style = getAgentStatusStyle(status);
  const sizeClass = size === "md" ? "px-2.5 py-1 text-xs gap-2" : "px-2 py-0.5 text-[11px] gap-1.5";

  return (
    <span
      data-status={status}
      className={`inline-flex shrink-0 items-center rounded-full border font-medium tracking-wide ${sizeClass} ${style.badgeClass}`}
    >
      <span className="relative flex h-2 w-2" aria-hidden="true">
        {style.pulse ? (
          <span
            className={`absolute inline-flex h-full w-full animate-ping rounded-full opacity-60 ${style.dotClass}`}
          />
        ) : null}
        <span className={`relative inline-flex h-2 w-2 rounded-full ${style.dotClass}`} />
      </span>
      <span>{style.label}</span>
    </span>
  );
}
