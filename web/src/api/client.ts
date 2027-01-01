import type {
  ActionResult,
  ApiErrorPayload,
  AuthMeResponse,
  DoctorResponse,
  EditorTarget,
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
    return apiRequest<RevokeSessionResponse>(
      `/api/auth/sessions/${encodeURIComponent(id)}`,
      {
        method: "DELETE",
      },
    );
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
    return apiRequest<ActionResult>(
      `/api/workspaces/${encodeURIComponent(name)}/${action}`,
      {
        method: "POST",
      },
    );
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
};
