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
