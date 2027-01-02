export interface ApiErrorPayload {
  error: string;
}

export interface OkResponse {
  ok?: boolean;
  status?: string;
  message?: string;
}

export interface ActionResult {
  ok?: boolean;
  status?: string;
  message?: string;
  output?: string;
}

export interface HostCapabilities {
  editors: boolean;
}

export interface AuthMeResponse {
  authenticated: boolean;
  readOnly: boolean;
  via?: string;
  expiresAt?: string;
  tailscaleUser?: string;
  remoteUrl?: string;
  hostCapabilities: HostCapabilities;
}

export interface PairRequest {
  code: string;
}

export interface PairResponse {
  authenticated: true;
  via: string;
  expiresAt: string;
}

export interface PairCodeResponse {
  code: string;
  url: string;
  expiresAt: string;
  svg: string;
}

export interface DoctorCheck {
  name: string;
  ok: boolean;
  detail: string;
}

export interface DoctorResponse {
  ok: boolean;
  checks: DoctorCheck[];
}

export interface SystemInfoResponse {
  version: string;
  commit: string;
  buildDate: string;
  readOnly: boolean;
  remoteUrl?: string;
  doctorOk: boolean;
  doctorChecks: DoctorCheck[];
}

export interface PortItem {
  hostPort: number;
  sandboxPort: number;
  source: string;
  url: string;
}

export interface RemoteItem {
  name: string;
  port: number;
  httpsPort: number;
  url: string;
}

export interface WorkspaceSummary {
  name: string;
  status: string;
  sandbox: string;
  image: string;
  path: string;
  projectsVolume: string;
  configVolume: string;
  ports: PortItem[];
  remotes: RemoteItem[];
}

export interface WorkspacesResponse {
  workspaces: WorkspaceSummary[];
}

export interface CredItem {
  name: string;
  scope: string;
  allowHosts: string[];
}

export interface SigningInfo {
  username: string;
  email: string;
  alias: string;
  pubKey: string;
  configured: boolean;
}

export interface WorkspaceDetail extends WorkspaceSummary {
  packages: string[];
  extraBinaries: string[];
  declaredPorts: string[];
  allowRegistries: boolean;
  workspaceAllowHosts: string[];
  effectiveAllowHosts: string[];
  effectiveBinaries: string[];
  creds: CredItem[];
  signing: SigningInfo | null;
}

export interface StopAllResponse {
  stopped: string[];
  skipped?: string[];
  errors?: string[];
}

export type WorkspaceAction = "start" | "stop" | "restart" | "rebuild";

export type EditorTarget = "vscode" | "zed";

export interface PortsResponse {
  ports: PortItem[];
}

export type LogSource = "all" | "gateway" | "sandbox";

export type LogLevel = "" | "error" | "warn" | "info" | "debug";

export interface ActiveSession {
  id: string;
  device: string;
  via: "local" | "remote" | string;
  tailscaleUser?: string;
  createdAt: string;
  lastSeenAt: string;
  expiresAt: string;
  current: boolean;
}

export interface SessionInfo {
  id?: string;
  device?: string;
  via: string;
  expiresAt?: string;
  tailscaleUser?: string;
}

export type ProfileSession = SessionInfo;

export interface SessionsResponse {
  sessions: ActiveSession[];
}

export interface RevokeSessionResponse {
  status?: string;
  ok?: boolean;
  message?: string;
  currentRevoked?: boolean;
}

export interface ProfileResponse {
  username: string;
  email: string;
  alias: string;
  pubKey: string;
  hasSigningKey: boolean;
  session: SessionInfo;
  sessions?: ActiveSession[];
  warnings?: string[];
}

export interface UpdateGitProfileRequest {
  username: string;
  email: string;
}

export interface UpdateGitProfileResponse {
  ok?: boolean;
  username: string;
  email: string;
  sessions?: ActiveSession[];
  warnings?: string[];
}

export interface AllowHostEntry {
  host: string;
  isDefault: boolean;
}

export interface SettingsResponse {
  image: string;
  allowRegistries: boolean;
  allowHosts: AllowHostEntry[];
  warnings?: string[];
}

export interface UpdateSettingsRequest {
  image?: string;
  allowRegistries?: boolean;
}

// ACP Agent Control Plane

export type AgentKind = "opencode" | "agy" | "copilot";

export type AgentSessionStatus =
  | "starting"
  | "idle"
  | "working"
  | "waiting_approval"
  | "waiting_input"
  | "failed"
  | "archived";

export interface AgentSessionMetrics {
  turns: number;
  inputTokens: number;
  outputTokens: number;
  cachedReadTokens: number;
  reasoningTokens: number;
  contextUsed: number;
  contextLimit: number;
  costUsd: number;
  costReported: boolean;
  durationMs: number;
  toolCalls: number;
  toolErrors: number;
  toolCounts?: Record<string, number>;
}

export interface AgentSessionSummary {
  id: string;
  workspace: string;
  agent: AgentKind;
  nativeSessionId?: string;
  title: string;
  workdir: string;
  model?: string;
  mode?: string;
  status: AgentSessionStatus;
  supportsSteering: boolean;
  pendingApprovals: number;
  pendingElicitations: number;
  metrics: AgentSessionMetrics;
  createdAt: string;
  updatedAt: string;
  archivedAt?: string;
  lastError?: string;
  needsLogin?: boolean;
  loginCommand?: string;
}

export interface NormalizedAgentEvent {
  seq: number;
  type: string;
  timestamp: string;
  turnId?: string;
  data: Record<string, unknown>;
}

export interface PermissionOption {
  id: string;
  label: string;
  kind?: string;
}

export interface PendingPermission {
  requestId: string;
  turnId?: string;
  toolCallId?: string;
  kind?: string;
  readOnly?: boolean;
  summary: string;
  command?: string;
  diff?: string;
  options?: PermissionOption[];
}

export interface PendingElicitation {
  requestId: string;
  turnId?: string;
  message: string;
  schema?: Record<string, unknown>;
}

export interface ConfigOptionChoice {
  value: string;
  label?: string;
  name?: string;
  description?: string;
}

export interface ConfigOption {
  id: string;
  name?: string;
  label?: string;
  category?: string;
  description?: string;
  currentValue?: string;
  value?: string;
  options?: ConfigOptionChoice[];
}

export interface AgentSessionDetail extends Omit<AgentSessionSummary, "pendingElicitations"> {
  events: NormalizedAgentEvent[];
  pendingPermissions: PendingPermission[];
  pendingElicitations: PendingElicitation[];
  configOptions: ConfigOption[];
  resumeCommand?: string;
}

export interface AgentSessionsResponse {
  sessions: AgentSessionSummary[];
  pendingAttentionCount: number;
}

export interface MetricsBucket {
  sessions: number;
  turns: number;
  inputTokens: number;
  outputTokens: number;
  cachedReadTokens: number;
  reasoningTokens: number;
  costUsd: number;
  costReported: boolean;
  durationMs: number;
  toolCalls: number;
  toolErrors: number;
}

export interface AgentMetricsSummary {
  days: number;
  totalSessions: number;
  totalTurns: number;
  inputTokens: number;
  outputTokens: number;
  cachedReadTokens: number;
  reasoningTokens: number;
  costUsd: number;
  costReported: boolean;
  durationMs: number;
  toolCalls: number;
  toolErrors: number;
  byAgent: Record<string, MetricsBucket>;
  byWorkspace: Record<string, MetricsBucket>;
}

export interface AgentFleetEvent {
  type: string;
  timestamp?: string;
  workspace?: string;
  sessionId?: string;
  status?: AgentSessionStatus;
  session?: AgentSessionSummary;
  pendingAttentionCount: number;
}

export interface ListAgentSessionsParams {
  workspace?: string;
  agent?: AgentKind | "";
  status?: AgentSessionStatus | "";
  archived?: boolean;
}

export interface GetAgentMetricsParams {
  workspace?: string;
  agent?: AgentKind | "";
  days?: number | "all";
}

export interface CreateAgentSessionRequest {
  agent: AgentKind;
  title?: string;
  workdir?: string;
  prompt?: string;
  model?: string;
  autoApprove?: boolean;
  resumeNativeId?: string;
}

export interface AgentPromptRequest {
  prompt: string;
  steer?: boolean;
}

export interface AgentPromptResponse {
  status: string;
  turnId?: string;
}

export type AgentPermissionDecision = "allow_once" | "allow_session" | "deny";

export interface AgentPermissionRequest {
  optionId?: string;
  decision?: AgentPermissionDecision;
}

export type AgentElicitationAction = "accept" | "decline" | "cancel";

export interface AgentElicitationRequest {
  action: AgentElicitationAction;
  content?: Record<string, unknown>;
}

export interface AgentConfigUpdateRequest {
  configId: string;
  value: string;
}

export interface AgentSessionDiffResponse {
  workdir: string;
  status: string;
  diff: string;
  truncated: boolean;
  filesChanged: number;
  linesAdded: number;
  linesRemoved: number;
}

export interface DiscoveredAgentSession {
  workspace: string;
  agent: AgentKind;
  nativeSessionId: string;
  title: string;
  workdir: string;
  updatedAt: string;
  trackedId?: string;
}

export interface DiscoverAgentSessionsResponse {
  sessions: DiscoveredAgentSession[];
  errors?: Record<string, string>;
}
