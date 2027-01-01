import { Loader2 } from "lucide-react";
import { Layout } from "./components/Layout";
import { AuthProvider, useAuth } from "./context/AuthContext";
import { RouterProvider, useRouter } from "./context/RouterContext";
import { ToastProvider } from "./context/ToastContext";
import { useTheme } from "./hooks/useTheme";
import { AgentSessionPage } from "./pages/AgentSessionPage";
import { AgentsPage } from "./pages/AgentsPage";
import { FleetPage } from "./pages/FleetPage";
import { LoginPage } from "./pages/LoginPage";
import { LogsPage } from "./pages/LogsPage";
import { ProfilePage } from "./pages/ProfilePage";
import { SettingsPage } from "./pages/SettingsPage";
import { WorkspaceDetailPage } from "./pages/WorkspaceDetailPage";

function safeDecode(segment: string): string {
  try {
    return decodeURIComponent(segment);
  } catch {
    return segment;
  }
}

function matchAgentSession(pathname: string): { workspaceName: string; sessionId: string } | null {
  const prefix = "/workspaces/";
  if (!pathname.startsWith(prefix)) {
    return null;
  }
  const rest = pathname.slice(prefix.length).replace(/\/+$/, "");
  const parts = rest.split("/");
  if (parts.length !== 3 || parts[1] !== "agents" || !parts[0] || !parts[2]) {
    return null;
  }
  return {
    workspaceName: safeDecode(parts[0]),
    sessionId: safeDecode(parts[2]),
  };
}

function matchWorkspaceDetail(pathname: string): string | null {
  const prefix = "/workspaces/";
  if (!pathname.startsWith(prefix)) {
    return null;
  }
  const rest = pathname.slice(prefix.length).replace(/\/+$/, "");
  if (!rest || rest.includes("/")) {
    return null;
  }
  return safeDecode(rest);
}

function AppRoutes() {
  useTheme();
  const { auth, loading } = useAuth();
  const { pathname } = useRouter();

  if (loading) {
    return (
      <div className="flex min-h-screen flex-col items-center justify-center bg-zinc-50 text-zinc-600 dark:bg-zinc-950 dark:text-zinc-400">
        <Loader2 className="h-6 w-6 animate-spin text-sky-500" />
        <p className="mt-3 text-sm">Connecting to dotdev…</p>
      </div>
    );
  }

  if (!auth?.authenticated || pathname === "/login") {
    return <LoginPage />;
  }

  const agentSessionMatch = matchAgentSession(pathname);
  if (agentSessionMatch !== null) {
    return (
      <Layout>
        <AgentSessionPage
          workspaceName={agentSessionMatch.workspaceName}
          sessionId={agentSessionMatch.sessionId}
        />
      </Layout>
    );
  }

  const workspaceName = matchWorkspaceDetail(pathname);
  if (workspaceName !== null) {
    return (
      <Layout>
        <WorkspaceDetailPage workspaceName={workspaceName} />
      </Layout>
    );
  }

  if (pathname === "/agents") {
    return (
      <Layout>
        <AgentsPage />
      </Layout>
    );
  }

  if (pathname === "/logs") {
    return (
      <Layout>
        <LogsPage />
      </Layout>
    );
  }

  if (pathname === "/profile") {
    return (
      <Layout>
        <ProfilePage />
      </Layout>
    );
  }

  if (pathname === "/settings") {
    return (
      <Layout>
        <SettingsPage />
      </Layout>
    );
  }

  return (
    <Layout>
      <FleetPage />
    </Layout>
  );
}

export function App() {
  return (
    <RouterProvider>
      <ToastProvider>
        <AuthProvider>
          <AppRoutes />
        </AuthProvider>
      </ToastProvider>
    </RouterProvider>
  );
}
