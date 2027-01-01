import type {
  ActionResult,
  AgentConfigUpdateRequest,
  AgentElicitationRequest,
  AgentKind,
  AgentMetricsSummary,
  AgentPermissionRequest,
  AgentPromptRequest,
  AgentPromptResponse,
  AgentSessionDetail,
  AgentSessionDiffResponse,
  AgentSessionMetrics,
  AgentSessionSummary,
  AgentSessionsResponse,
  ApiErrorPayload,
  AuthMeResponse,
  CreateAgentSessionRequest,
  DiscoverAgentSessionsResponse,
  DoctorResponse,
  EditorTarget,
  GetAgentMetricsParams,
  ListAgentSessionsParams,
  OkResponse,
  PairCodeResponse,
  PairResponse,
  PortItem,
  PortsResponse,
  ProfileResponse,
  RevokeSessionResponse,
  SessionsResponse,
  SettingsResponse,
  StopAllResponse,
  SystemInfoResponse,
  UpdateGitProfileRequest,
  UpdateGitProfileResponse,
  UpdateSettingsRequest,
  WorkspaceAction,
  WorkspaceDetail,
  WorkspaceSummary,
  WorkspacesResponse,
} from "./types";

export class ApiError extends Error {
  readonly status: number;

  constructor(status: number, message: string) {
    super(message);
    this.name = "ApiError";
    this.status = status;
  }
}

type UnauthorizedHandler = () => void;

let unauthorizedHandler: UnauthorizedHandler | null = null;

export function setUnauthorizedHandler(handler: UnauthorizedHandler | null): void {
  unauthorizedHandler = handler;
}

export function triggerUnauthorized(): void {
  unauthorizedHandler?.();
}

const MUTATING_METHODS = new Set(["POST", "PUT", "PATCH", "DELETE"]);

interface RequestOptions {
  method?: "GET" | "POST" | "PUT" | "PATCH" | "DELETE";
  body?: unknown;
  signal?: AbortSignal;
  suppressUnauthorized?: boolean;
}

export async function apiRequest<T>(path: string, options: RequestOptions = {}): Promise<T> {
  const method = options.method ?? "GET";
  const headers: Record<string, string> = {
    Accept: "application/json",
  };

  if (MUTATING_METHODS.has(method)) {
    headers["X-Dotdev-CSRF"] = "1";
  }

  let body: string | undefined;
  if (options.body !== undefined) {
    headers["Content-Type"] = "application/json";
    body = JSON.stringify(options.body);
  }

  const response = await fetch(path, {
    method,
    headers,
    body,
    credentials: "same-origin",
    signal: options.signal,
  });

  if (!response.ok) {
    let message = response.statusText || `Request failed (${response.status})`;
    try {
      const payload = (await response.json()) as Partial<ApiErrorPayload>;
      if (typeof payload.error === "string" && payload.error.trim().length > 0) {
        message = payload.error;
      }
    } catch {
      // Fall back to HTTP status text when response is not JSON.
    }

    if (response.status === 401 && !options.suppressUnauthorized) {
      unauthorizedHandler?.();
    }

    throw new ApiError(response.status, message);
  }

  if (response.status === 204) {
    return undefined as T;
  }

  return (await response.json()) as T;
}

function normalizeWorkspaceSummary(ws: WorkspaceSummary): WorkspaceSummary {
  return {
    ...ws,
    ports: ws.ports ?? [],
    remotes: ws.remotes ?? [],
  };
}

function normalizeWorkspaceDetail(detail: WorkspaceDetail): WorkspaceDetail {
  return {
    ...detail,
    ...normalizeWorkspaceSummary(detail),
    allowRegistries: detail.allowRegistries ?? false,
    packages: detail.packages ?? [],
    extraBinaries: detail.extraBinaries ?? [],
    declaredPorts: detail.declaredPorts ?? [],
    workspaceAllowHosts: detail.workspaceAllowHosts ?? [],
    effectiveAllowHosts: detail.effectiveAllowHosts ?? [],
    effectiveBinaries: detail.effectiveBinaries ?? [],
    creds: (detail.creds ?? []).map((cred) => ({
      ...cred,
      allowHosts: cred.allowHosts ?? [],
    })),
    signing: detail.signing ?? null,
  };
}

function normalizeSettings(settings: SettingsResponse): SettingsResponse {
  return {
    ...settings,
    allowHosts: settings.allowHosts ?? [],
  };
}

function normalizeAgentMetrics(metrics?: Partial<AgentSessionMetrics>): AgentSessionMetrics {
  return {
    turns: metrics?.turns ?? 0,
    inputTokens: metrics?.inputTokens ?? 0,
    outputTokens: metrics?.outputTokens ?? 0,
    cachedReadTokens: metrics?.cachedReadTokens ?? 0,
    reasoningTokens: metrics?.reasoningTokens ?? 0,
    contextUsed: metrics?.contextUsed ?? 0,
    contextLimit: metrics?.contextLimit ?? 0,
    costUsd: metrics?.costUsd ?? 0,
    costReported: metrics?.costReported ?? false,
    durationMs: metrics?.durationMs ?? 0,
    toolCalls: metrics?.toolCalls ?? 0,
    toolErrors: metrics?.toolErrors ?? 0,
    toolCounts: metrics?.toolCounts ?? undefined,
  };
}

function normalizeAgentSessionSummary(session: AgentSessionSummary): AgentSessionSummary {
  return {
    ...session,
    supportsSteering: session.supportsSteering ?? false,
    pendingApprovals: session.pendingApprovals ?? 0,
    pendingElicitations: session.pendingElicitations ?? 0,
    metrics: normalizeAgentMetrics(session.metrics),
  };
}

function normalizeAgentSessionDetail(detail: AgentSessionDetail): AgentSessionDetail {
  return {
    ...detail,
    supportsSteering: detail.supportsSteering ?? false,
    pendingApprovals: detail.pendingApprovals ?? 0,
    metrics: normalizeAgentMetrics(detail.metrics),
    events: detail.events ?? [],
    pendingPermissions: detail.pendingPermissions ?? [],
    pendingElicitations: Array.isArray(detail.pendingElicitations)
      ? detail.pendingElicitations
      : [],
    configOptions: detail.configOptions ?? [],
  };
}

function normalizeAgentMetricsSummary(summary: AgentMetricsSummary): AgentMetricsSummary {
  return {
    days: summary.days ?? 0,
    totalSessions: summary.totalSessions ?? 0,
    totalTurns: summary.totalTurns ?? 0,
    inputTokens: summary.inputTokens ?? 0,
    outputTokens: summary.outputTokens ?? 0,
    cachedReadTokens: summary.cachedReadTokens ?? 0,
    reasoningTokens: summary.reasoningTokens ?? 0,
    costUsd: summary.costUsd ?? 0,
    costReported: summary.costReported ?? false,
    durationMs: summary.durationMs ?? 0,
    toolCalls: summary.toolCalls ?? 0,
    toolErrors: summary.toolErrors ?? 0,
    byAgent: summary.byAgent ?? {},
    byWorkspace: summary.byWorkspace ?? {},
  };
}

export const api = {
  // Auth
  getAuthMe(signal?: AbortSignal): Promise<AuthMeResponse> {
    return apiRequest<AuthMeResponse>("/api/auth/me", {
      signal,
      suppressUnauthorized: true,
    });
  },

  pair(code: string): Promise<PairResponse> {
    return apiRequest<PairResponse>("/api/auth/pair", {
      method: "POST",
      body: { code },
      suppressUnauthorized: true,
    });
  },

  logout(): Promise<OkResponse> {
    return apiRequest<OkResponse>("/api/auth/logout", {
      method: "POST",
    });
  },

  createPairCode(): Promise<PairCodeResponse> {
    return apiRequest<PairCodeResponse>("/api/auth/pair-code", {
      method: "POST",
    });
  },

  revokeAllSessions(): Promise<OkResponse> {
    return apiRequest<OkResponse>("/api/auth/revoke-all", {
      method: "POST",
    });
  },

  async listSessions(signal?: AbortSignal): Promise<SessionsResponse> {
    const res = await apiRequest<SessionsResponse>("/api/auth/sessions", { signal });
    return {
      sessions: res.sessions ?? [],
    };
  },

  revokeSession(id: string): Promise<RevokeSessionResponse> {
    return apiRequest<RevokeSessionResponse>(`/api/auth/sessions/${encodeURIComponent(id)}`, {
      method: "DELETE",
    });
  },

  // System
  async getSystemInfo(signal?: AbortSignal): Promise<SystemInfoResponse> {
    const info = await apiRequest<SystemInfoResponse>("/api/system/info", { signal });
    return {
      ...info,
      doctorChecks: info.doctorChecks ?? [],
    };
  },

  async getSystemDoctor(signal?: AbortSignal): Promise<DoctorResponse> {
    const res = await apiRequest<DoctorResponse>("/api/system/doctor", { signal });
    return {
      ...res,
      checks: res.checks ?? [],
    };
  },

  // Workspaces
  async listWorkspaces(signal?: AbortSignal): Promise<WorkspacesResponse> {
    const raw = await apiRequest<WorkspaceSummary[] | WorkspacesResponse>("/api/workspaces", {
      signal,
    });
    const list = Array.isArray(raw) ? raw : (raw.workspaces ?? []);
    return { workspaces: list.map(normalizeWorkspaceSummary) };
  },

  async getWorkspace(name: string, signal?: AbortSignal): Promise<WorkspaceDetail> {
    const detail = await apiRequest<WorkspaceDetail>(
      `/api/workspaces/${encodeURIComponent(name)}`,
      { signal },
    );
    return normalizeWorkspaceDetail(detail);
  },

  async stopAllWorkspaces(): Promise<StopAllResponse> {
    const res = await apiRequest<StopAllResponse>("/api/workspaces/stop-all", {
      method: "POST",
    });
    return {
      ...res,
      stopped: res.stopped ?? [],
      skipped: res.skipped ?? [],
    };
  },

  runWorkspaceAction(name: string, action: WorkspaceAction): Promise<ActionResult> {
    return apiRequest<ActionResult>(`/api/workspaces/${encodeURIComponent(name)}/${action}`, {
      method: "POST",
    });
  },

  openWorkspaceEditor(name: string, target: EditorTarget): Promise<ActionResult> {
    return apiRequest<ActionResult>(
      `/api/workspaces/${encodeURIComponent(name)}/editor/${target}`,
      {
        method: "POST",
      },
    );
  },

  // Ports
  async listWorkspacePorts(name: string, signal?: AbortSignal): Promise<PortsResponse> {
    const raw = await apiRequest<PortItem[] | PortsResponse>(
      `/api/workspaces/${encodeURIComponent(name)}/ports`,
      { signal },
    );
    return { ports: Array.isArray(raw) ? raw : (raw.ports ?? []) };
  },

  async exposeWorkspacePorts(name: string, ports: string[]): Promise<PortsResponse> {
    const raw = await apiRequest<PortItem[] | PortsResponse>(
      `/api/workspaces/${encodeURIComponent(name)}/ports`,
      {
        method: "POST",
        body: { ports },
      },
    );
    return { ports: Array.isArray(raw) ? raw : (raw.ports ?? []) };
  },

  stopWorkspacePort(name: string, port: number | "all"): Promise<OkResponse> {
    return apiRequest<OkResponse>(
      `/api/workspaces/${encodeURIComponent(name)}/ports/${encodeURIComponent(String(port))}`,
      {
        method: "DELETE",
      },
    );
  },

  // Profile
  async getProfile(signal?: AbortSignal): Promise<ProfileResponse> {
    const res = await apiRequest<ProfileResponse>("/api/profile", { signal });
    return {
      ...res,
      sessions: res.sessions ?? [],
    };
  },

  async updateGitProfile(payload: UpdateGitProfileRequest): Promise<UpdateGitProfileResponse> {
    const res = await apiRequest<UpdateGitProfileResponse>("/api/profile/git", {
      method: "PUT",
      body: payload,
    });
    return {
      ...res,
      sessions: res.sessions ?? [],
    };
  },

  // Settings
  async getSettings(signal?: AbortSignal): Promise<SettingsResponse> {
    const res = await apiRequest<SettingsResponse>("/api/settings", { signal });
    return normalizeSettings(res);
  },

  async updateSettings(payload: UpdateSettingsRequest): Promise<SettingsResponse> {
    const res = await apiRequest<SettingsResponse>("/api/settings", {
      method: "PUT",
      body: payload,
    });
    return normalizeSettings(res);
  },

  async addAllowHost(host: string): Promise<SettingsResponse> {
    const res = await apiRequest<SettingsResponse>("/api/settings/allow-hosts", {
      method: "POST",
      body: { host },
    });
    return normalizeSettings(res);
  },

  async removeAllowHost(host: string): Promise<SettingsResponse> {
    const res = await apiRequest<SettingsResponse>(
      `/api/settings/allow-hosts/${encodeURIComponent(host)}`,
      {
        method: "DELETE",
      },
    );
    return normalizeSettings(res);
  },

  // ACP Agents
  async listAgentSessions(
    params: ListAgentSessionsParams = {},
    signal?: AbortSignal,
  ): Promise<AgentSessionsResponse> {
    const search = new URLSearchParams();
    if (params.workspace) {
      search.set("workspace", params.workspace);
    }
    if (params.agent) {
      search.set("agent", params.agent);
    }
    if (params.status) {
      search.set("status", params.status);
    }
    if (params.archived !== undefined) {
      search.set("archived", String(params.archived));
    }
    const qs = search.toString();
    const res = await apiRequest<AgentSessionsResponse>(
      qs ? `/api/agents/sessions?${qs}` : "/api/agents/sessions",
      { signal },
    );
    return {
      sessions: (res.sessions ?? []).map(normalizeAgentSessionSummary),
      pendingAttentionCount: res.pendingAttentionCount ?? 0,
    };
  },

  async getAgentMetrics(
    params: GetAgentMetricsParams = {},
    signal?: AbortSignal,
  ): Promise<AgentMetricsSummary> {
    const search = new URLSearchParams();
    if (params.workspace) {
      search.set("workspace", params.workspace);
    }
    if (params.agent) {
      search.set("agent", params.agent);
    }
    if (params.days !== undefined) {
      search.set("days", String(params.days));
    }
    const qs = search.toString();
    const res = await apiRequest<AgentMetricsSummary>(
      qs ? `/api/agents/metrics?${qs}` : "/api/agents/metrics",
      { signal },
    );
    return normalizeAgentMetricsSummary(res);
  },

  async listWorkspaceAgentSessions(
    workspace: string,
    signal?: AbortSignal,
  ): Promise<AgentSessionsResponse> {
    const res = await apiRequest<AgentSessionsResponse>(
      `/api/workspaces/${encodeURIComponent(workspace)}/agents/sessions`,
      { signal },
    );
    return {
      sessions: (res.sessions ?? []).map(normalizeAgentSessionSummary),
      pendingAttentionCount: res.pendingAttentionCount ?? 0,
    };
  },

  async discoverWorkspaceAgents(
    workspace: string,
    agent?: AgentKind,
    signal?: AbortSignal,
  ): Promise<DiscoverAgentSessionsResponse> {
    const search = new URLSearchParams();
    if (agent) {
      search.set("agent", agent);
    }
    const qs = search.toString();
    const base = `/api/workspaces/${encodeURIComponent(workspace)}/agents/discover`;
    const res = await apiRequest<DiscoverAgentSessionsResponse>(qs ? `${base}?${qs}` : base, {
      signal,
    });
    return {
      sessions: res.sessions ?? [],
      errors: res.errors,
    };
  },

  async createAgentSession(
    workspace: string,
    payload: CreateAgentSessionRequest,
  ): Promise<AgentSessionDetail> {
    const res = await apiRequest<AgentSessionDetail>(
      `/api/workspaces/${encodeURIComponent(workspace)}/agents/sessions`,
      {
        method: "POST",
        body: payload,
      },
    );
    return normalizeAgentSessionDetail(res);
  },

  async getAgentSession(
    workspace: string,
    id: string,
    afterSeq = 0,
    signal?: AbortSignal,
  ): Promise<AgentSessionDetail> {
    const search = new URLSearchParams();
    if (afterSeq > 0) {
      search.set("afterSeq", String(afterSeq));
    }
    const qs = search.toString();
    const base = `/api/workspaces/${encodeURIComponent(workspace)}/agents/sessions/${encodeURIComponent(id)}`;
    const res = await apiRequest<AgentSessionDetail>(qs ? `${base}?${qs}` : base, { signal });
    return normalizeAgentSessionDetail(res);
  },

  sendAgentPrompt(
    workspace: string,
    id: string,
    payload: AgentPromptRequest,
  ): Promise<AgentPromptResponse> {
    return apiRequest<AgentPromptResponse>(
      `/api/workspaces/${encodeURIComponent(workspace)}/agents/sessions/${encodeURIComponent(id)}/prompt`,
      {
        method: "POST",
        body: payload,
      },
    );
  },

  resolveAgentPermission(
    workspace: string,
    id: string,
    reqId: string,
    payload: AgentPermissionRequest,
  ): Promise<OkResponse> {
    return apiRequest<OkResponse>(
      `/api/workspaces/${encodeURIComponent(workspace)}/agents/sessions/${encodeURIComponent(id)}/permissions/${encodeURIComponent(reqId)}`,
      {
        method: "POST",
        body: payload,
      },
    );
  },

  resolveAgentElicitation(
    workspace: string,
    id: string,
    reqId: string,
    payload: AgentElicitationRequest,
  ): Promise<OkResponse> {
    return apiRequest<OkResponse>(
      `/api/workspaces/${encodeURIComponent(workspace)}/agents/sessions/${encodeURIComponent(id)}/elicitations/${encodeURIComponent(reqId)}`,
      {
        method: "POST",
        body: payload,
      },
    );
  },

  cancelAgentTurn(workspace: string, id: string): Promise<OkResponse> {
    return apiRequest<OkResponse>(
      `/api/workspaces/${encodeURIComponent(workspace)}/agents/sessions/${encodeURIComponent(id)}/cancel`,
      {
        method: "POST",
      },
    );
  },

  async updateAgentConfig(
    workspace: string,
    id: string,
    payload: AgentConfigUpdateRequest,
  ): Promise<AgentSessionDetail> {
    const res = await apiRequest<AgentSessionDetail>(
      `/api/workspaces/${encodeURIComponent(workspace)}/agents/sessions/${encodeURIComponent(id)}/config`,
      {
        method: "PATCH",
        body: payload,
      },
    );
    return normalizeAgentSessionDetail(res);
  },

  getAgentSessionDiff(
    workspace: string,
    id: string,
    signal?: AbortSignal,
  ): Promise<AgentSessionDiffResponse> {
    return apiRequest<AgentSessionDiffResponse>(
      `/api/workspaces/${encodeURIComponent(workspace)}/agents/sessions/${encodeURIComponent(id)}/diff`,
      { signal },
    );
  },

  deleteAgentSession(workspace: string, id: string, purge = false): Promise<OkResponse> {
    return apiRequest<OkResponse>(
      `/api/workspaces/${encodeURIComponent(workspace)}/agents/sessions/${encodeURIComponent(id)}?purge=${purge ? "true" : "false"}`,
      {
        method: "DELETE",
      },
    );
  },
};
