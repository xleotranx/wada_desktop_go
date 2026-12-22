export const PROTOCOL_VERSION = 1;

type FrameOp = 0x01 | 0x02;
export const OP_TERM_OUTPUT = 0x01;
export const OP_TERM_INPUT = 0x02;

// Envelope types, as internal/protocol/envelope.go spells them.
export const ENV_HELLO = "hello";
export const ENV_SERVER_INFO = "server_info";
export const ENV_PING = "ping";
export const ENV_PONG = "pong";
export const ENV_RPC_REQUEST = "rpc.request";
export const ENV_RPC_RESPONSE = "rpc.response";
export const ENV_EVENT = "event";

// Event kinds, as internal/protocol/messages.go spells them.
export const EV_TEXT_DELTA = "text_delta";
export const EV_APPROVAL_REQUESTED = "approval_requested";
export const EV_INTERACTION_REQUESTED = "interaction_requested";
export const EV_TURN_STARTED = "turn_started";
export const EV_TURN_SUCCEEDED = "turn_succeeded";
export const EV_TURN_FAILED = "turn_failed";
export const EV_TURN_INTERRUPTED = "turn_interrupted";
export const EV_SESSION_RENAMED = "session_renamed";
export const EV_WORKER_UPDATED = "worker_updated";
export const EV_TERMINAL_UPDATED = "terminal_updated";
export const EV_WORKSPACE_UPDATED = "workspace_updated";
export const EV_SCHEDULE_UPDATED = "schedule_updated";
export const EV_APP_UPDATED = "app_updated";
export const EV_APP_OPEN = "app_open";
export const EV_PORTS_CHANGED = "ports_changed";

export interface Envelope<T = unknown> {
  type:
    | typeof ENV_HELLO
    | typeof ENV_SERVER_INFO
    | typeof ENV_PING
    | typeof ENV_PONG
    | typeof ENV_RPC_REQUEST
    | typeof ENV_RPC_RESPONSE
    | typeof ENV_EVENT;
  requestId?: string;
  subscriptionId?: string;
  method?: string;
  payload?: T;
  error?: { code: string; message: string };
}

export interface ServerInfo {
  serverId: string;
  hostname?: string;
  version: string;
  protocolVersion: number;
  origin: string;
  features?: string[];
}

export interface SessionInfo {
  id: string;
  title: string;
  directory: string;
  workspace?: string; // the active workspace at directory, if any
  provider?: string;
  model?: { provider: string; id: string };
  updated?: number;
}

/** A repository or folder the daemon knows; its workspaces are its working directories. */
export interface ProjectInfo {
  id: string;
  root: string;
  name: string;
  inbox?: boolean;
  created: number;
  archived?: number;
}

/** One working directory of a project: the project's own, or a worktree. */
export interface WorkspaceInfo {
  id: string;
  project: string;
  isolation: "project" | "worktree" | "existing";
  directory: string;
  worktreeRoot?: string;
  owned?: boolean;
  branch?: string;
  baseRef?: string;
  pr?: number;
  title?: string;
  created: number;
  archived?: number;
}

/** A workspace's wada.json as the daemon read it. */
export interface WorkspaceConfig {
  found: boolean;
  hash?: string;
  trusted?: boolean;
  error?: string;
  setup?: string[];
  teardown?: string[];
  setupTerminal?: TerminalInfo;
  services?: ServiceStatus[];
}

/** A wada.json service, its port and the terminal it last ran in. */
export interface ServiceStatus {
  name: string;
  command: string;
  port: number;
  terminal?: TerminalInfo;
}

export interface WorkspaceFile {
  text: string;
  revision: string;
}

export interface WorkspaceRefs {
  worktrees?: { path: string; branch?: string; isMain?: boolean }[];
}

/** How a new worktree workspace starts. */
export interface WorkspaceCreate {
  project: string;
  isolation: "worktree" | "existing";
  mode?: "branch-off" | "checkout-branch" | "checkout-pr";
  from?: string;
  pr?: number;
  path?: string;
  slug?: string;
  title?: string;
}

/** A named way to start an agent: harness, model, effort, mode and opening instructions. */
export interface AgentProfile {
  name: string;
  description?: string;
  provider?: string;
  model?: { provider?: string; id?: string; variant?: string };
  effort?: string;
  mode?: string;
  instructions?: string;
  args?: string[];
  env?: Record<string, string>;
  source: "user" | "project";
}

export interface HarnessSaveRequest {
  id: string;
  name?: string;
  binary: string;
  args?: string[];
  env?: Record<string, string>;
  description?: string;
}

/**
 * What a schedule does and when: prompt on cron or every (a Go duration), in
 * the daemon's local time. With session it is a heartbeat to that
 * conversation; without, each run starts one in workspace or directory.
 */
export interface ScheduleSpec {
  name: string;
  prompt: string;
  cron?: string;
  every?: string;
  session?: string;
  directory?: string;
  workspace?: string;
  provider?: string;
  profile?: string;
  mode?: string;
  paused?: boolean;
}

/** A kept schedule and how its runs went. */
export interface Schedule extends ScheduleSpec {
  id: string;
  created: number;
  nextRun?: number;
  lastRun?: number;
  lastStatus?: "ran" | "skipped" | "failed";
  lastError?: string;
  lastSession?: string;
  removed?: boolean;
}

/** How a message sent while a turn runs reaches the agent. */
export type Delivery = "steer" | "queue" | "interrupt";

interface ToolInfo {
  id: string;
  name: string;
  kind?: string;
  command?: string;
  status: string;
  output?: string[];
}

interface MessagePart {
  kind: "text" | "reasoning" | "tool" | "other";
  text?: string;
  tool?: ToolInfo;
}

export interface SessionMessage {
  id: string;
  role: "user" | "assistant" | "other";
  text?: string;
  parts?: MessagePart[];
}

export interface ApprovalItem {
  session: string;
  id: string;
  kind: string;
  action: string;
  resources?: string[];
  noAlways?: boolean;
  settled?: boolean;
}

// PendingApproval is an approval still waiting for its reply, with the
// conversation that shows it: its own, or the parent of the worker that asked.
export interface PendingApproval {
  shownIn: string;
  approval: ApprovalItem;
}

export interface InteractionItem {
  session: string;
  id: string;
  kind: "confirm" | "select" | "input" | "editor";
  title?: string;
  message?: string;
  options?: string[];
  placeholder?: string;
  prefill?: string;
  settled?: boolean;
  questions?: {
    key: string;
    title: string;
    description?: string;
    options?: { value: string; label: string; description?: string }[];
    multiple?: boolean;
    custom?: boolean;
  }[];
}

export interface DaemonEvent {
  kind: string;
  session?: string;
  epoch?: number;
  seq?: number;
  text?: { message?: string; ordinal?: number; delta?: string; text?: string };
  tool?: ToolInfo;
  approval?: ApprovalItem;
  interaction?: InteractionItem;
  worker?: WorkerInfo;
  terminal?: TerminalInfo;
  project?: ProjectInfo;
  workspace?: WorkspaceInfo;
  schedule?: Schedule;
  app?: MiniApp;
  ports?: PortForward[];
  error?: string;
  title?: string;
}

export interface MiniApp {
  id: string;
  workspace: string;
  session?: string;
  title: string;
  source: string;
  state?: Record<string, unknown>;
  revision: number;
  updatedAt: number;
  archived?: boolean;
}

export interface SearchHit {
  sessionId: string;
  workspace?: string;
  title?: string;
  entryId: string;
  role: string;
  timestamp?: number;
  snippet: string;
}

export interface InspectedMessage {
  index: number;
  role: string;
  estimatedTokens: number;
  chars: number;
  preview: string;
}

export interface InspectedTask {
  id: string;
  kind: string;
  status: string;
}

export interface ConfigProvenance {
  key: string;
  scopeKind: string;
  scopeId?: string;
  mode: string;
  summary?: string;
}

export interface ToolPolicy {
  allow?: string[];
  deny?: string[];
}

export interface SessionInspection {
  session: string;
  title?: string;
  directory?: string;
  model: { provider?: string; id?: string; variant?: string };
  mode: string;
  policy?: ToolPolicy;
  cost?: number;
  systemPrompt?: string;
  systemPromptTokens?: number;
  estimatedTokens?: number;
  entryCount?: number;
  messageCount?: number;
  directTools?: string[];
  callableTools?: string[];
  messages?: InspectedMessage[];
  tasks?: InspectedTask[];
  scheduling?: string;
  pendingApprovals?: ApprovalItem[];
  config?: ConfigProvenance[];
  metaJson?: string;
}

export interface MCPServerConfig {
  name: string;
  url: string;
  token?: string;
}

export interface EffectiveConfig {
  instructions?: string;
  modelDefault: { provider?: string; id?: string; variant?: string };
  modeDefault?: string;
  toolPolicy?: ToolPolicy;
  mcpServers?: MCPServerConfig[];
  disabledTools?: string[];
  codemode?: boolean;
  provenance?: ConfigProvenance[];
}

export interface PortForward {
  id: string;
  workspace?: string;
  service?: string;
  port: number;
  name: string;
  openedBy?: string;
  trustedService?: boolean;
  createdAt: number;
}

export interface PortHTTPProxyRequest {
  id: string;
  method: string;
  path: string;
  headers?: Record<string, string>;
  body?: string;
}

export interface PortHTTPProxyResponse {
  status: number;
  headers?: Record<string, string>;
  body?: string;
}

export interface HarnessInfo {
  id: string;
  kind: string;
  name: string;
  description?: string;
  binary?: string;
  available: boolean;
}

export interface WorkerInfo {
  id: string;
  parentSession?: string;
  provider: string;
  name: string;
  directory: string;
  branch?: string;
  status: string;
}

export interface FileChange {
  path: string;
  status: "added" | "modified" | "deleted";
  added?: number;
  removed?: number;
  patch?: string;
}

export interface TerminalInfo {
  id: string;
  name: string;
  directory: string;
  shell?: string;
  cols: number;
  rows: number;
  pid?: number;
  running: boolean;
  exitCode?: number;
}

export function encodeBinaryFrame(op: FrameOp, channel: number, payload: Uint8Array): Uint8Array<ArrayBuffer> {
  const out = new Uint8Array(2 + payload.length);
  out[0] = op;
  out[1] = channel & 0xff;
  out.set(payload, 2);
  return out;
}

export function decodeBinaryFrame(raw: Uint8Array): {
  op: number;
  channel: number;
  payload: Uint8Array;
} | null {
  if (raw.length < 2) return null;
  return {
    op: raw[0],
    channel: raw[1],
    payload: raw.slice(2),
  };
}
