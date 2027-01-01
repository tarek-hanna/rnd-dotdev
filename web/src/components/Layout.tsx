import { Bot, Eye, Layers, LogOut, ScrollText, Settings, Terminal, User } from "lucide-react";
import { type ReactNode, useEffect, useState } from "react";
import { api } from "../api/client";
import { subscribeAgentFleetStream } from "../api/sse";
import type { SystemInfoResponse } from "../api/types";
import { useAuth } from "../context/AuthContext";
import { useRouter } from "../context/RouterContext";

interface LayoutProps {
  children: ReactNode;
}

interface NavItem {
  label: string;
  path: string;
  icon: typeof Layers;
  matches: (pathname: string) => boolean;
}

const NAV_ITEMS: NavItem[] = [
  {
    label: "Fleet",
    path: "/",
    icon: Layers,
    matches: (pathname) =>
      pathname === "/" || (pathname.startsWith("/workspaces/") && !pathname.includes("/agents/")),
  },
  {
    label: "Agents",
    path: "/agents",
    icon: Bot,
    matches: (pathname) =>
      pathname === "/agents" ||
      (pathname.startsWith("/workspaces/") && pathname.includes("/agents/")),
  },
  {
    label: "Logs",
    path: "/logs",
    icon: ScrollText,
    matches: (pathname) => pathname === "/logs",
  },
  {
    label: "Profile",
    path: "/profile",
    icon: User,
    matches: (pathname) => pathname === "/profile",
  },
  {
    label: "Settings",
    path: "/settings",
    icon: Settings,
    matches: (pathname) => pathname === "/settings",
  },
];

export function Layout({ children }: LayoutProps) {
  const { auth, logout } = useAuth();
  const { pathname, navigate } = useRouter();
  const [sysInfo, setSysInfo] = useState<SystemInfoResponse | null>(null);
  const [pendingAttentionCount, setPendingAttentionCount] = useState<number>(0);

  useEffect(() => {
    const controller = new AbortController();
    void api
      .getSystemInfo(controller.signal)
      .then((info) => setSysInfo(info))
      .catch(() => {
        // Non-blocking health badge.
      });
    void api
      .listAgentSessions({ archived: false }, controller.signal)
      .then((res) => setPendingAttentionCount(res.pendingAttentionCount ?? 0))
      .catch(() => {
        // Non-blocking attention count badge.
      });
    return () => controller.abort();
  }, []);

  useEffect(() => {
    return subscribeAgentFleetStream({
      onFleet: (evt) => {
        if (typeof evt.pendingAttentionCount === "number") {
          setPendingAttentionCount(evt.pendingAttentionCount);
        }
      },
    });
  }, []);

  const readOnly = Boolean(auth?.readOnly || sysInfo?.readOnly);

  return (
    <div className="min-h-screen bg-zinc-50 text-zinc-900 dark:bg-zinc-950 dark:text-zinc-100">
      {/* Desktop Sidebar */}
      <aside className="fixed inset-y-0 left-0 z-30 hidden w-60 flex-col border-r border-zinc-200 bg-white/95 backdrop-blur-md md:flex dark:border-zinc-800/90 dark:bg-zinc-950/95">
        <div className="flex h-16 items-center gap-2.5 border-b border-zinc-200 px-5 dark:border-zinc-800/80">
          <div className="flex h-8 w-8 items-center justify-center rounded-lg bg-sky-500/15 text-sky-600 ring-1 ring-sky-500/30 dark:text-sky-400">
            <Terminal className="h-4 w-4" />
          </div>
          <div className="min-w-0">
            <div className="text-sm font-semibold tracking-tight text-zinc-900 dark:text-zinc-100">
              dotdev
            </div>
            <div className="text-[11px] font-medium tracking-wider text-zinc-500 uppercase dark:text-zinc-400">
              Mission Control
            </div>
          </div>
        </div>

        <nav aria-label="Primary navigation" className="flex-1 space-y-1 p-3">
          {NAV_ITEMS.map((item) => {
            const Icon = item.icon;
            const active = item.matches(pathname);
            const showAttention = item.path === "/agents" && pendingAttentionCount > 0;
            return (
              <button
                key={item.path}
                type="button"
                onClick={() => navigate(item.path)}
                aria-current={active ? "page" : undefined}
                className={`flex w-full items-center gap-3 rounded-xl px-3 py-2.5 text-sm font-medium transition ${
                  active
                    ? "bg-sky-500/12 text-sky-700 ring-1 ring-sky-500/25 dark:text-sky-300"
                    : "text-zinc-600 hover:bg-zinc-100 hover:text-zinc-900 dark:text-zinc-400 dark:hover:bg-zinc-900 dark:hover:text-zinc-100"
                }`}
              >
                <Icon className="h-4 w-4 shrink-0" />
                <span className="flex-1 text-left">{item.label}</span>
                {showAttention ? (
                  <span
                    aria-label={`${pendingAttentionCount} agent sessions need attention`}
                    className="inline-flex min-w-[20px] items-center justify-center rounded-full bg-amber-500 px-1.5 py-0.5 font-mono text-[10px] font-bold text-white"
                  >
                    {pendingAttentionCount > 99 ? "99+" : pendingAttentionCount}
                  </span>
                ) : null}
              </button>
            );
          })}
        </nav>

        <div className="border-t border-zinc-200 p-3 dark:border-zinc-800/80">
          <div className="flex items-center gap-1.5">
            {sysInfo ? (
              <button
                type="button"
                onClick={() => navigate("/settings")}
                className="flex min-w-0 flex-1 items-center justify-between gap-2 rounded-xl border border-zinc-200 bg-zinc-50 px-3 py-2 text-left text-xs transition hover:border-zinc-300 dark:border-zinc-800 dark:bg-zinc-900/70 dark:hover:border-zinc-700"
              >
                <span className="flex min-w-0 items-center gap-2 truncate font-medium text-zinc-700 dark:text-zinc-200">
                  <span
                    className={`h-2 w-2 shrink-0 rounded-full ${
                      sysInfo.doctorOk ? "bg-emerald-400" : "bg-amber-400"
                    }`}
                  />
                  <span className="truncate">{sysInfo.doctorOk ? "Healthy" : "Check Doctor"}</span>
                </span>
                <span className="shrink-0 font-mono text-[11px] text-zinc-500">
                  {sysInfo.version}
                </span>
              </button>
            ) : (
              <div className="flex-1" />
            )}
            <button
              type="button"
              onClick={() => void logout()}
              title="Sign out"
              aria-label="Sign out"
              className="flex shrink-0 items-center justify-center rounded-xl border border-zinc-200 p-2 text-zinc-600 transition hover:border-rose-500/40 hover:bg-rose-500/10 hover:text-rose-500 dark:border-zinc-800 dark:text-zinc-400"
            >
              <LogOut className="h-4 w-4" />
            </button>
          </div>
        </div>
      </aside>

      {/* Mobile Top Header */}
      <header className="sticky top-0 z-30 flex h-14 items-center justify-between border-b border-zinc-200 bg-white/90 px-4 backdrop-blur-md md:hidden dark:border-zinc-800/90 dark:bg-zinc-950/90">
        <button type="button" onClick={() => navigate("/")} className="flex items-center gap-2">
          <div className="flex h-7 w-7 items-center justify-center rounded-lg bg-sky-500/15 text-sky-600 dark:text-sky-400">
            <Terminal className="h-4 w-4" />
          </div>
          <span className="text-sm font-semibold tracking-tight">dotdev</span>
        </button>

        <div className="flex items-center gap-2">
          {sysInfo ? (
            <button
              type="button"
              onClick={() => navigate("/settings")}
              className="inline-flex items-center gap-1.5 rounded-full border border-zinc-200 bg-zinc-50 px-2.5 py-1 text-[11px] font-medium text-zinc-700 dark:border-zinc-800 dark:bg-zinc-900 dark:text-zinc-300"
            >
              <span
                className={`h-1.5 w-1.5 rounded-full ${
                  sysInfo.doctorOk ? "bg-emerald-400" : "bg-amber-400"
                }`}
              />
              {sysInfo.doctorOk ? "Healthy" : "Doctor"}
            </button>
          ) : null}
        </div>
      </header>

      {/* Main Content */}
      <div className="flex min-h-screen flex-col pb-20 md:pb-0 md:pl-60">
        {readOnly ? (
          <div className="border-b border-amber-500/30 bg-amber-500/10 px-4 py-2 text-xs font-medium text-amber-800 dark:text-amber-200">
            <div className="mx-auto flex max-w-6xl items-center gap-2">
              <Eye className="h-3.5 w-3.5 shrink-0" />
              <span>
                Read-only monitoring mode is active (<code>--read-only</code>). Lifecycle and
                configuration mutations are disabled.
              </span>
            </div>
          </div>
        ) : null}

        <main className="mx-auto w-full max-w-6xl flex-1 px-4 py-5 sm:px-6 lg:px-8">
          {children}
        </main>
      </div>

      {/* Mobile Bottom Tab Bar */}
      <nav
        aria-label="Mobile navigation"
        className="safe-bottom fixed inset-x-0 bottom-0 z-30 border-t border-zinc-200 bg-white/95 backdrop-blur-md md:hidden dark:border-zinc-800/90 dark:bg-zinc-950/95"
      >
        <div className="grid grid-cols-5">
          {NAV_ITEMS.map((item) => {
            const Icon = item.icon;
            const active = item.matches(pathname);
            const showAttention = item.path === "/agents" && pendingAttentionCount > 0;
            return (
              <button
                key={item.path}
                type="button"
                onClick={() => navigate(item.path)}
                aria-current={active ? "page" : undefined}
                className={`flex min-h-[52px] flex-col items-center justify-center gap-1 px-1.5 pt-2 pb-1 text-[11px] font-medium transition ${
                  active
                    ? "text-sky-600 dark:text-sky-400"
                    : "text-zinc-500 hover:text-zinc-800 dark:text-zinc-400 dark:hover:text-zinc-200"
                }`}
              >
                <span className="relative">
                  <Icon className="h-5 w-5" />
                  {showAttention ? (
                    <span
                      aria-hidden="true"
                      className="absolute -top-1 -right-2 inline-flex min-w-[16px] items-center justify-center rounded-full bg-amber-500 px-1 font-mono text-[9px] font-bold text-white"
                    >
                      {pendingAttentionCount > 9 ? "9+" : pendingAttentionCount}
                    </span>
                  ) : null}
                </span>
                <span>{item.label}</span>
              </button>
            );
          })}
        </div>
      </nav>
    </div>
  );
}
