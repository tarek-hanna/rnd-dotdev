import type { AgentKind, AgentSessionStatus } from "../api/types";

export const AGENT_KINDS: AgentKind[] = ["opencode", "agy", "copilot"];

export interface AgentMeta {
  kind: AgentKind;
  label: string;
  description: string;
  badgeClass: string;
  dotClass: string;
  buttonClass: string;
}

export const AGENT_META: Record<AgentKind, AgentMeta> = {
  opencode: {
    kind: "opencode",
    label: "OpenCode",
    description: "OpenCode ACP coding agent",
    badgeClass:
      "border-emerald-500/35 bg-emerald-500/10 text-emerald-700 dark:border-emerald-500/30 dark:bg-emerald-500/15 dark:text-emerald-300",
    dotClass: "bg-emerald-500 dark:bg-emerald-400",
    buttonClass:
      "border-emerald-500/35 bg-emerald-500/10 text-emerald-700 hover:bg-emerald-500/20 dark:text-emerald-300",
  },
  agy: {
    kind: "agy",
    label: "Agy",
    description: "Antigravity ACP coding agent",
    badgeClass:
      "border-sky-500/35 bg-sky-500/10 text-sky-700 dark:border-sky-500/30 dark:bg-sky-500/15 dark:text-sky-300",
    dotClass: "bg-sky-500 dark:bg-sky-400",
    buttonClass:
      "border-sky-500/35 bg-sky-500/10 text-sky-700 hover:bg-sky-500/20 dark:text-sky-300",
  },
  copilot: {
    kind: "copilot",
    label: "Copilot",
    description: "GitHub Copilot ACP agent",
    badgeClass:
      "border-violet-500/35 bg-violet-500/10 text-violet-700 dark:border-violet-500/30 dark:bg-violet-500/15 dark:text-violet-300",
    dotClass: "bg-violet-500 dark:bg-violet-400",
    buttonClass:
      "border-violet-500/35 bg-violet-500/10 text-violet-700 hover:bg-violet-500/20 dark:text-violet-300",
  },
};

export function getAgentLabel(agent: string): string {
  if (agent === "opencode" || agent === "agy" || agent === "copilot") {
    return AGENT_META[agent].label;
  }
  return agent;
}

export function isAttentionStatus(status: AgentSessionStatus): boolean {
  return status === "waiting_approval" || status === "waiting_input";
}

export function formatTokens(count: number): string {
  if (!Number.isFinite(count) || count <= 0) {
    return "0";
  }
  if (count >= 1_000_000) {
    return `${(count / 1_000_000).toFixed(count >= 10_000_000 ? 1 : 2)}M`;
  }
  if (count >= 1_000) {
    return `${(count / 1_000).toFixed(count >= 100_000 ? 0 : 1)}k`;
  }
  return String(Math.round(count));
}

export function formatCost(costUsd: number, costReported: boolean): string {
  if (!costReported) {
    return "Plan / N/A";
  }
  if (!Number.isFinite(costUsd) || costUsd <= 0) {
    return "$0.00";
  }
  if (costUsd < 0.01) {
    return `$${costUsd.toFixed(4)}`;
  }
  return `$${costUsd.toFixed(2)}`;
}

export function formatDuration(durationMs: number): string {
  if (!Number.isFinite(durationMs) || durationMs <= 0) {
    return "0s";
  }
  if (durationMs < 1_000) {
    return `${Math.round(durationMs)}ms`;
  }
  const totalSeconds = Math.floor(durationMs / 1_000);
  if (totalSeconds < 60) {
    return `${(durationMs / 1_000).toFixed(totalSeconds < 10 ? 1 : 0)}s`;
  }
  const minutes = Math.floor(totalSeconds / 60);
  const seconds = totalSeconds % 60;
  if (minutes < 60) {
    return seconds > 0 ? `${minutes}m ${seconds}s` : `${minutes}m`;
  }
  const hours = Math.floor(minutes / 60);
  const remMinutes = minutes % 60;
  return remMinutes > 0 ? `${hours}h ${remMinutes}m` : `${hours}h`;
}

export function formatRelativeTime(iso: string): string {
  if (!iso) {
    return "—";
  }
  const date = new Date(iso);
  const ms = date.getTime();
  if (Number.isNaN(ms)) {
    return iso;
  }
  if (date.getUTCFullYear() <= 1) {
    return "—";
  }
  const diffSeconds = Math.floor((Date.now() - ms) / 1_000);
  if (diffSeconds < 45) {
    return "just now";
  }
  const diffMinutes = Math.floor(diffSeconds / 60);
  if (diffMinutes < 60) {
    return `${diffMinutes}m ago`;
  }
  const diffHours = Math.floor(diffMinutes / 60);
  if (diffHours < 24) {
    return `${diffHours}h ago`;
  }
  const diffDays = Math.floor(diffHours / 24);
  if (diffDays < 14) {
    return `${diffDays}d ago`;
  }
  return date.toLocaleDateString();
}

export function getContextPercentage(used: number, limit: number): number | null {
  if (!Number.isFinite(limit) || limit <= 0 || !Number.isFinite(used) || used < 0) {
    return null;
  }
  return Math.min(100, Math.round((used / limit) * 100));
}
