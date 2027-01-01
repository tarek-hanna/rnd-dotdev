interface StatusBadgeProps {
  status: string;
  size?: "sm" | "md";
}

interface StatusStyle {
  label: string;
  dotClass: string;
  badgeClass: string;
  pulse: boolean;
}

function getStatusStyle(rawStatus: string): StatusStyle {
  const normalized = rawStatus.trim().toLowerCase();

  if (normalized === "running" || normalized === "ready" || normalized === "healthy" || normalized === "ok") {
    return {
      label: rawStatus.trim() || "Running",
      dotClass: "bg-emerald-400",
      badgeClass:
        "border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300",
      pulse: true,
    };
  }

  if (
    normalized === "starting" ||
    normalized === "rebuilding" ||
    normalized === "creating" ||
    normalized === "pending" ||
    normalized === "degraded" ||
    normalized === "warning"
  ) {
    return {
      label: rawStatus.trim() || "Pending",
      dotClass: "bg-amber-400",
      badgeClass: "border-amber-500/30 bg-amber-500/10 text-amber-700 dark:text-amber-300",
      pulse: true,
    };
  }

  if (normalized === "error" || normalized === "failed" || normalized === "unhealthy") {
    return {
      label: rawStatus.trim() || "Error",
      dotClass: "bg-rose-400",
      badgeClass: "border-rose-500/30 bg-rose-500/10 text-rose-700 dark:text-rose-300",
      pulse: false,
    };
  }

  return {
    label: rawStatus.trim() || "Stopped",
    dotClass: "bg-zinc-400 dark:bg-zinc-500",
    badgeClass: "border-zinc-300 bg-zinc-100 text-zinc-700 dark:border-zinc-700 dark:bg-zinc-800/80 dark:text-zinc-300",
    pulse: false,
  };
}

export function StatusBadge({ status, size = "sm" }: StatusBadgeProps) {
  const style = getStatusStyle(status);
  const sizeClass =
    size === "md" ? "px-2.5 py-1 text-xs gap-2" : "px-2 py-0.5 text-[11px] gap-1.5";

  return (
    <span
      className={`inline-flex items-center rounded-full border font-medium capitalize tracking-wide ${sizeClass} ${style.badgeClass}`}
    >
      <span className="relative flex h-2 w-2">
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
