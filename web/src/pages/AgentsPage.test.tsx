import "@testing-library/jest-dom/vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type {
  AgentMetricsSummary,
  AgentSessionDetail,
  AgentSessionSummary,
  DiscoveredAgentSession,
  WorkspaceSummary,
} from "../api/types";
import { AuthProvider } from "../context/AuthContext";
import { RouterProvider } from "../context/RouterContext";
import { ToastProvider } from "../context/ToastContext";
import { AgentsPage } from "./AgentsPage";

function resolveRequestUrl(input: RequestInfo | URL): string {
  if (typeof input === "string") {
    return input;
  }
  if (input instanceof URL) {
    return input.toString();
  }
  return input.url;
}

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

const WORKSPACES: WorkspaceSummary[] = [
  {
    name: "api-service",
    status: "running",
    sandbox: "dotdev-api-service",
    image: "dotdev/openshell-agent:latest",
    path: "/Users/dev/api-service",
    projectsVolume: "vol-proj-1",
    configVolume: "vol-cfg-1",
    ports: [],
    remotes: [],
  },
  {
    name: "web-app",
    status: "running",
    sandbox: "dotdev-web-app",
    image: "dotdev/openshell-agent:latest",
    path: "/Users/dev/web-app",
    projectsVolume: "vol-proj-2",
    configVolume: "vol-cfg-2",
    ports: [],
    remotes: [],
  },
];

const ACTIVE_SESSIONS: AgentSessionSummary[] = [
  {
    id: "aaaaaaaaaaaaaaaa",
    workspace: "api-service",
    agent: "opencode",
    title: "Refactor auth middleware",
    workdir: "/workspace/projects/api-service",
    model: "claude-sonnet-4",
    status: "waiting_approval",
    supportsSteering: true,
    pendingApprovals: 1,
    pendingElicitations: 0,
    metrics: {
      turns: 4,
      inputTokens: 12400,
      outputTokens: 3100,
      cachedReadTokens: 8000,
      reasoningTokens: 0,
      contextUsed: 24000,
      contextLimit: 200000,
      costUsd: 0.42,
      costReported: true,
      durationMs: 18500,
      toolCalls: 7,
      toolErrors: 0,
    },
    createdAt: "2027-01-01T10:00:00Z",
    updatedAt: "2027-01-01T10:15:00Z",
  },
  {
    id: "bbbbbbbbbbbbbbbb",
    workspace: "web-app",
    agent: "agy",
    title: "Build dashboard charts",
    workdir: "/workspace/projects/web-app",
    model: "gemini-2.5-pro",
    status: "working",
    supportsSteering: false,
    pendingApprovals: 0,
    pendingElicitations: 0,
    metrics: {
      turns: 2,
      inputTokens: 6000,
      outputTokens: 1800,
      cachedReadTokens: 2000,
      reasoningTokens: 500,
      contextUsed: 12000,
      contextLimit: 100000,
      costUsd: 0,
      costReported: false,
      durationMs: 9200,
      toolCalls: 3,
      toolErrors: 0,
    },
    createdAt: "2027-01-01T10:05:00Z",
    updatedAt: "2027-01-01T10:14:00Z",
  },
  {
    id: "cccccccccccccccc",
    workspace: "web-app",
    agent: "copilot",
    title: "Fix unit test flake",
    workdir: "/workspace/projects/web-app",
    status: "waiting_input",
    supportsSteering: true,
    pendingApprovals: 0,
    pendingElicitations: 1,
    metrics: {
      turns: 1,
      inputTokens: 3200,
      outputTokens: 900,
      cachedReadTokens: 0,
      reasoningTokens: 0,
      contextUsed: 0,
      contextLimit: 0,
      costUsd: 0,
      costReported: false,
      durationMs: 4100,
      toolCalls: 2,
      toolErrors: 1,
    },
    createdAt: "2027-01-01T10:08:00Z",
    updatedAt: "2027-01-01T10:12:00Z",
  },
];

const ARCHIVED_SESSIONS: AgentSessionSummary[] = [
  {
    id: "dddddddddddddddd",
    workspace: "api-service",
    agent: "copilot",
    title: "Completed migration cleanup",
    workdir: "/workspace/projects/api-service",
    status: "archived",
    supportsSteering: false,
    pendingApprovals: 0,
    pendingElicitations: 0,
    metrics: {
      turns: 5,
      inputTokens: 15000,
      outputTokens: 4200,
      cachedReadTokens: 3000,
      reasoningTokens: 0,
      contextUsed: 0,
      contextLimit: 0,
      costUsd: 0,
      costReported: false,
      durationMs: 22000,
      toolCalls: 9,
      toolErrors: 0,
    },
    createdAt: "2026-12-30T10:00:00Z",
    updatedAt: "2026-12-30T11:00:00Z",
    archivedAt: "2026-12-30T11:05:00Z",
  },
];

const METRICS_REPORTED: AgentMetricsSummary = {
  days: 7,
  totalSessions: 4,
  totalTurns: 12,
  inputTokens: 36600,
  outputTokens: 10000,
  cachedReadTokens: 13000,
  reasoningTokens: 500,
  costUsd: 0.42,
  costReported: true,
  durationMs: 53800,
  toolCalls: 21,
  toolErrors: 1,
  byAgent: {
    opencode: {
      sessions: 1,
      turns: 4,
      inputTokens: 12400,
      outputTokens: 3100,
      cachedReadTokens: 8000,
      reasoningTokens: 0,
      costUsd: 0.42,
      costReported: true,
      durationMs: 18500,
      toolCalls: 7,
      toolErrors: 0,
    },
    agy: {
      sessions: 1,
      turns: 2,
      inputTokens: 6000,
      outputTokens: 1800,
      cachedReadTokens: 2000,
      reasoningTokens: 500,
      costUsd: 0,
      costReported: false,
      durationMs: 9200,
      toolCalls: 3,
      toolErrors: 0,
    },
    copilot: {
      sessions: 2,
      turns: 6,
      inputTokens: 18200,
      outputTokens: 5100,
      cachedReadTokens: 3000,
      reasoningTokens: 0,
      costUsd: 0,
      costReported: false,
      durationMs: 26100,
      toolCalls: 11,
      toolErrors: 1,
    },
  },
  byWorkspace: {
    "api-service": {
      sessions: 2,
      turns: 9,
      inputTokens: 27400,
      outputTokens: 7300,
      cachedReadTokens: 11000,
      reasoningTokens: 0,
      costUsd: 0.42,
      costReported: true,
      durationMs: 40500,
      toolCalls: 16,
      toolErrors: 0,
    },
    "web-app": {
      sessions: 2,
      turns: 3,
      inputTokens: 9200,
      outputTokens: 2700,
      cachedReadTokens: 2000,
      reasoningTokens: 500,
      costUsd: 0,
      costReported: false,
      durationMs: 13300,
      toolCalls: 5,
      toolErrors: 1,
    },
  },
};

const DISCOVERED_CLI_SESSIONS: DiscoveredAgentSession[] = [
  {
    workspace: "api-service",
    agent: "agy",
    nativeSessionId: "conv-agy-1234567890abcdef",
    title: "Debug container TLS handshake",
    workdir: "/workspace/projects/api-service",
    updatedAt: "2027-01-01T10:10:00Z",
  },
  {
    workspace: "api-service",
    agent: "opencode",
    nativeSessionId: "ses_opencode_99887766",
    title: "Refactor auth middleware",
    workdir: "/workspace/projects/api-service",
    updatedAt: "2027-01-01T10:15:00Z",
    trackedId: "aaaaaaaaaaaaaaaa",
  },
];

const RESUMED_SESSION_DETAIL: AgentSessionDetail = {
  id: "resumed-session-42",
  workspace: "api-service",
  agent: "agy",
  nativeSessionId: "conv-agy-1234567890abcdef",
  title: "Debug container TLS handshake",
  workdir: "/workspace/projects/api-service",
  status: "idle",
  supportsSteering: false,
  pendingApprovals: 0,
  pendingElicitations: [],
  pendingPermissions: [],
  events: [],
  configOptions: [],
  metrics: {
    turns: 0,
    inputTokens: 0,
    outputTokens: 0,
    cachedReadTokens: 0,
    reasoningTokens: 0,
    contextUsed: 0,
    contextLimit: 0,
    costUsd: 0,
    costReported: false,
    durationMs: 0,
    toolCalls: 0,
    toolErrors: 0,
  },
  createdAt: "2027-01-01T10:20:00Z",
  updatedAt: "2027-01-01T10:20:00Z",
};

function renderAgentsPage() {
  return render(
    <RouterProvider>
      <AuthProvider>
        <ToastProvider>
          <AgentsPage />
        </ToastProvider>
      </AuthProvider>
    </RouterProvider>,
  );
}

describe("AgentsPage", () => {
  beforeEach(() => {
    window.history.replaceState(null, "", "/agents");
  });

  afterEach(() => {
    vi.restoreAllMocks();
    window.history.replaceState(null, "", "/");
  });

  it("renders metrics strip, pinned attention queue, and workspace-grouped sessions tagged by agent", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = resolveRequestUrl(input);
      if (url === "/api/auth/me") {
        return jsonResponse({
          authenticated: true,
          readOnly: false,
          via: "local",
          hostCapabilities: { editors: true },
        });
      }
      if (url === "/api/workspaces") {
        return jsonResponse({ workspaces: WORKSPACES });
      }
      if (url.startsWith("/api/agents/sessions")) {
        const parsed = new URL(url, "http://localhost");
        const archived = parsed.searchParams.get("archived") === "true";
        const agent = parsed.searchParams.get("agent");
        const list = (archived ? ARCHIVED_SESSIONS : ACTIVE_SESSIONS).filter(
          (s) => !agent || s.agent === agent,
        );
        return jsonResponse({ sessions: list, pendingAttentionCount: 2 });
      }
      if (url.startsWith("/api/agents/metrics")) {
        return jsonResponse(METRICS_REPORTED);
      }
      return jsonResponse({ error: "not found" }, 404);
    });

    renderAgentsPage();

    // Metrics strip
    const metricsSection = await screen.findByLabelText("Usage metrics and consumption");
    expect(await within(metricsSection).findByText("36.6k / 10.0k")).toBeInTheDocument();
    expect(within(metricsSection).getByText("Cached: 13.0k")).toBeInTheDocument();
    expect(within(metricsSection).getAllByText("$0.42")).toHaveLength(2);
    expect(within(metricsSection).getByText("12 turns")).toBeInTheDocument();
    expect(within(metricsSection).getByText(/21 tool calls/)).toBeInTheDocument();
    expect(within(metricsSection).getAllByText("Plan / N/A").length).toBeGreaterThanOrEqual(1);

    // Pinned Attention Queue shows both waiting_approval & waiting_input sessions
    const attentionSection = screen.getByLabelText("Attention queue");
    expect(within(attentionSection).getByText("Attention Queue (2)")).toBeInTheDocument();
    expect(within(attentionSection).getByText("Refactor auth middleware")).toBeInTheDocument();
    expect(within(attentionSection).getByText("Fix unit test flake")).toBeInTheDocument();
    expect(within(attentionSection).getByText("Needs Approval")).toBeInTheDocument();
    expect(within(attentionSection).getByText("Needs Input")).toBeInTheDocument();

    // Agent tagging present for all three agent kinds
    expect(screen.getAllByText("OpenCode").length).toBeGreaterThanOrEqual(2);
    expect(screen.getAllByText("Agy").length).toBeGreaterThanOrEqual(2);
    expect(screen.getAllByText("Copilot").length).toBeGreaterThanOrEqual(2);

    // New Session button visible in write mode
    expect(screen.getByRole("button", { name: /new session/i })).toBeInTheDocument();

    // Switch to History tab and verify archived session renders
    fireEvent.click(screen.getByRole("tab", { name: /history/i }));
    expect(await screen.findByText("Completed migration cleanup")).toBeInTheDocument();
  });

  it("displays Plan / N/A when metrics cost is unreported and updates timeframe queries", async () => {
    const fetchMock = vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = resolveRequestUrl(input);
      if (url === "/api/auth/me") {
        return jsonResponse({
          authenticated: true,
          readOnly: false,
          via: "local",
          hostCapabilities: { editors: true },
        });
      }
      if (url === "/api/workspaces") {
        return jsonResponse({ workspaces: WORKSPACES });
      }
      if (url.startsWith("/api/agents/sessions")) {
        return jsonResponse({ sessions: [ACTIVE_SESSIONS[1]], pendingAttentionCount: 0 });
      }
      if (url.startsWith("/api/agents/metrics")) {
        return jsonResponse({
          ...METRICS_REPORTED,
          costUsd: 0,
          costReported: false,
        });
      }
      return jsonResponse({ error: "not found" }, 404);
    });

    renderAgentsPage();

    const metricsSection = await screen.findByLabelText("Usage metrics and consumption");
    expect(within(metricsSection).getAllByText("Plan / N/A").length).toBeGreaterThanOrEqual(1);
    expect(screen.queryByLabelText("Attention queue")).not.toBeInTheDocument();

    fireEvent.click(within(metricsSection).getByRole("button", { name: "30d" }));
    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith("/api/agents/metrics?days=30", expect.any(Object));
    });
  });

  it("hides New Session button when readOnly is true", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = resolveRequestUrl(input);
      if (url === "/api/auth/me") {
        return jsonResponse({
          authenticated: true,
          readOnly: true,
          via: "remote",
          hostCapabilities: { editors: false },
        });
      }
      if (url === "/api/workspaces") {
        return jsonResponse({ workspaces: WORKSPACES });
      }
      if (url.startsWith("/api/agents/sessions")) {
        return jsonResponse({ sessions: ACTIVE_SESSIONS, pendingAttentionCount: 2 });
      }
      if (url.startsWith("/api/agents/metrics")) {
        return jsonResponse(METRICS_REPORTED);
      }
      return jsonResponse({ error: "not found" }, 404);
    });

    renderAgentsPage();

    expect(await screen.findByText("Build dashboard charts")).toBeInTheDocument();
    await waitFor(() => {
      expect(screen.queryByRole("button", { name: /new session/i })).not.toBeInTheDocument();
    });
  });

  it("discovers CLI sessions, opens tracked sessions, and resumes untracked sessions with resumeNativeId", async () => {
    const fetchMock = vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
      const url = resolveRequestUrl(input);
      if (url === "/api/auth/me") {
        return jsonResponse({
          authenticated: true,
          readOnly: false,
          via: "local",
          hostCapabilities: { editors: true },
        });
      }
      if (url === "/api/workspaces") {
        return jsonResponse({ workspaces: WORKSPACES });
      }
      if (url.startsWith("/api/agents/sessions")) {
        return jsonResponse({ sessions: ACTIVE_SESSIONS, pendingAttentionCount: 2 });
      }
      if (url.startsWith("/api/agents/metrics")) {
        return jsonResponse(METRICS_REPORTED);
      }
      if (url === "/api/workspaces/api-service/agents/discover") {
        return jsonResponse({
          sessions: DISCOVERED_CLI_SESSIONS,
          errors: { copilot: "Copilot CLI is not logged in" },
        });
      }
      if (url === "/api/workspaces/api-service/agents/sessions" && init?.method === "POST") {
        return jsonResponse(RESUMED_SESSION_DETAIL);
      }
      return jsonResponse({ error: "not found" }, 404);
    });

    renderAgentsPage();

    expect(await screen.findByText("Build dashboard charts")).toBeInTheDocument();

    // Switch to CLI Sessions tab
    fireEvent.click(screen.getByRole("tab", { name: /cli sessions/i }));

    const cliSection = await screen.findByLabelText("CLI Sessions");
    expect(
      await within(cliSection).findByText("Debug container TLS handshake"),
    ).toBeInTheDocument();
    expect(within(cliSection).getByText("Refactor auth middleware")).toBeInTheDocument();

    // Displays AgentBadges for both agy and opencode
    expect(cliSection.querySelector('[data-agent="agy"]')).toHaveTextContent("Agy");
    expect(cliSection.querySelector('[data-agent="opencode"]')).toHaveTextContent("OpenCode");

    // Non-fatal copilot error shown without hiding discovered sessions
    expect(within(cliSection).getByText(/Copilot CLI is not logged in/)).toBeInTheDocument();

    // Tracked session shows "Open" and navigates straight to tracked session
    const openBtn = within(cliSection).getByRole("button", { name: /^open$/i });
    expect(openBtn).toBeInTheDocument();
    fireEvent.click(openBtn);
    expect(window.location.pathname).toBe("/workspaces/api-service/agents/aaaaaaaaaaaaaaaa");

    // Untracked session shows "Resume in UI" and POSTs resumeNativeId
    const resumeBtn = within(cliSection).getByRole("button", { name: /resume in ui/i });
    fireEvent.click(resumeBtn);

    await waitFor(() => {
      const postCall = fetchMock.mock.calls.find(
        ([reqInput, reqInit]) =>
          resolveRequestUrl(reqInput) === "/api/workspaces/api-service/agents/sessions" &&
          reqInit?.method === "POST",
      );
      expect(postCall).toBeDefined();
      const body = JSON.parse(String(postCall?.[1]?.body ?? "{}"));
      expect(body).toEqual({
        agent: "agy",
        resumeNativeId: "conv-agy-1234567890abcdef",
        workdir: "/workspace/projects/api-service",
        title: "Debug container TLS handshake",
      });
    });

    await waitFor(() => {
      expect(window.location.pathname).toBe("/workspaces/api-service/agents/resumed-session-42");
    });
  });
});
