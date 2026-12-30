// 后端契约类型镜像：与 Go 端 internal/store/models.go、internal/server/api/dto.go、
// internal/server/core/engine.go、internal/protocol/messages.go 的 JSON 字段一一对应。
// 所有字段均为 camelCase；时间字段为 RFC3339 字符串。

// ---------------------------------------------------------------------------
// 枚举 / 状态常量（值与后端字符串完全一致）
// ---------------------------------------------------------------------------

export const MeetingStatus = {
  Draft: "DRAFT",
  Running: "RUNNING",
  Summarizing: "SUMMARIZING",
  AwaitingConfirmation: "AWAITING_CONFIRMATION",
  Confirmed: "CONFIRMED",
  Failed: "FAILED",
} as const;
export type MeetingStatus = (typeof MeetingStatus)[keyof typeof MeetingStatus];

export const Protocol = {
  Planning: "planning",
  ProblemSolving: "problem_solving",
  Verification: "verification",
  DecisionSelection: "decision_selection",
} as const;
export type Protocol = (typeof Protocol)[keyof typeof Protocol];

export const ProtocolSource = {
  Auto: "auto",
  Manual: "manual",
} as const;
export type ProtocolSource = (typeof ProtocolSource)[keyof typeof ProtocolSource];

export const RoleMode = {
  Manual: "manual",
  Auto: "auto",
} as const;
export type RoleMode = (typeof RoleMode)[keyof typeof RoleMode];

export const RoleSource = {
  Agent: "agent",
  Generated: "generated",
} as const;
export type RoleSource = (typeof RoleSource)[keyof typeof RoleSource];

export const PhaseStatus = {
  Pending: "PENDING",
  Running: "RUNNING",
  Done: "DONE",
  Skipped: "SKIPPED",
} as const;
export type PhaseStatus = (typeof PhaseStatus)[keyof typeof PhaseStatus];

export const SenderType = {
  Agent: "agent",
  System: "system",
  Tool: "tool",
} as const;
export type SenderType = (typeof SenderType)[keyof typeof SenderType];

export const ToolStatus = {
  Running: "running",
  Done: "done",
  Failed: "failed",
} as const;
export type ToolStatus = (typeof ToolStatus)[keyof typeof ToolStatus];

export const ActionItemStatus = {
  PendingConfirm: "PENDING_CONFIRM",
  Open: "OPEN",
  InProgress: "IN_PROGRESS",
  Done: "DONE",
} as const;
export type ActionItemStatus = (typeof ActionItemStatus)[keyof typeof ActionItemStatus];

export const Priority = {
  High: "high",
  Medium: "medium",
  Low: "low",
} as const;
export type Priority = (typeof Priority)[keyof typeof Priority];

export const UnresolvedIssueStatus = {
  Open: "open",
  Resolved: "resolved",
} as const;
export type UnresolvedIssueStatus =
  (typeof UnresolvedIssueStatus)[keyof typeof UnresolvedIssueStatus];

export const PhaseKey = {
  Frame: "frame",
  Propose: "propose",
  Challenge: "challenge",
  Converge: "converge",
} as const;
export type PhaseKey = (typeof PhaseKey)[keyof typeof PhaseKey];

// 固定 4 阶段顺序。
export const PHASE_KEYS: readonly PhaseKey[] = [
  PhaseKey.Frame,
  PhaseKey.Propose,
  PhaseKey.Challenge,
  PhaseKey.Converge,
];

// 后端统一错误码（internal/server/api/router.go）。
export const ApiErrorCode = {
  BadRequest: "BAD_REQUEST",
  NotFound: "NOT_FOUND",
  Conflict: "CONFLICT",
  Internal: "INTERNAL",
  NotImplemented: "NOT_IMPLEMENTED",
} as const;
export type ApiErrorCode = (typeof ApiErrorCode)[keyof typeof ApiErrorCode];

// ---------------------------------------------------------------------------
// 中文展示文案映射（供 UI 使用）
// ---------------------------------------------------------------------------

export const MEETING_STATUS_LABELS: Record<MeetingStatus, string> = {
  DRAFT: "草稿",
  RUNNING: "讨论中",
  SUMMARIZING: "总结中",
  AWAITING_CONFIRMATION: "待确认",
  CONFIRMED: "已确认开工",
  FAILED: "失败",
};

export const PROTOCOL_LABELS: Record<Protocol, string> = {
  planning: "计划",
  problem_solving: "问题解决",
  verification: "核验",
  decision_selection: "决策选择",
};

export const PROTOCOL_SOURCE_LABELS: Record<ProtocolSource, string> = {
  auto: "自动路由",
  manual: "手动指定",
};

export const ROLE_MODE_LABELS: Record<RoleMode, string> = {
  manual: "手动选择角色",
  auto: "自动生成角色",
};

export const ROLE_SOURCE_LABELS: Record<RoleSource, string> = {
  agent: "环境 Agent",
  generated: "自动生成",
};

export const PHASE_STATUS_LABELS: Record<PhaseStatus, string> = {
  PENDING: "待开始",
  RUNNING: "进行中",
  DONE: "已完成",
  SKIPPED: "已跳过",
};

export const SENDER_TYPE_LABELS: Record<SenderType, string> = {
  agent: "智能体",
  system: "系统",
  tool: "工具",
};

export const ACTION_ITEM_STATUS_LABELS: Record<ActionItemStatus, string> = {
  PENDING_CONFIRM: "待确认",
  OPEN: "待开工",
  IN_PROGRESS: "进行中",
  DONE: "已完成",
};

export const PRIORITY_LABELS: Record<Priority, string> = {
  high: "高",
  medium: "中",
  low: "低",
};

export const UNRESOLVED_ISSUE_STATUS_LABELS: Record<UnresolvedIssueStatus, string> = {
  open: "未解决",
  resolved: "已解决",
};

// 各协议的具体阶段名称由后端 MeetingPhase.phaseName 提供，此处为阶段键的通用文案。
export const PHASE_KEY_LABELS: Record<PhaseKey, string> = {
  frame: "框定",
  propose: "提案",
  challenge: "质询",
  converge: "收敛",
};

// ---------------------------------------------------------------------------
// 领域模型（internal/store/models.go）
// ---------------------------------------------------------------------------

export interface Agent {
  id: string;
  name: string;
  role: string;
  responsibilities: string;
  systemPrompt: string;
  model: string;
  temperature: number;
  // 工具插件类型（默认 llm）与规范化配置对象（默认 {}）。
  toolType: string;
  toolConfig: Record<string, unknown>;
  createdAt: string;
  updatedAt: string;
}

// ---------------------------------------------------------------------------
// 工具插件描述符（GET /api/tool-types，internal/tools/types.go）
// ---------------------------------------------------------------------------

export type ToolType = string;

export interface ConfigField {
  key: string;
  label: string;
  kind: string;
  placeholder?: string;
  help?: string;
  required?: boolean;
  default?: unknown;
  options?: string[];
}

export interface ToolPreset {
  name: string;
  description?: string;
  config: Record<string, unknown>;
}

export interface ToolCapability {
  name: string;
  description: string;
  inputSchema: Record<string, unknown>;
}

export interface ToolTypeDescriptor {
  type: ToolType;
  label: string;
  description: string;
  builtin: boolean;
  configFields: ConfigField[];
  defaultConfig: Record<string, unknown>;
  presets: ToolPreset[];
  capabilities: ToolCapability[];
}

export interface ToolTypesResponse {
  toolTypes: ToolTypeDescriptor[];
}

export interface Environment {
  id: string;
  name: string;
  description: string;
  createdAt: string;
  updatedAt: string;
}

export interface EnvironmentMember {
  environmentId: string;
  agentId: string;
  roleInEnv: string;
  joinedAt: string;
  agent?: Agent;
}

export interface UnresolvedIssue {
  id: string;
  text: string;
  phaseKey: PhaseKey;
  status: UnresolvedIssueStatus;
}

export interface CompletionCheckItem {
  item: string;
  passed: boolean;
  note: string;
}

export interface PhaseArtifact {
  summary: string;
  keyFindings: string[];
  decisions: string[];
  unresolvedIssues: string[];
  error?: string;
}

export interface Meeting {
  id: string;
  environmentId: string;
  topic: string;
  agenda: string;
  protocol: Protocol;
  protocolReason: string;
  protocolSource: ProtocolSource;
  roleMode: RoleMode;
  autoRoleCount: number;
  phaseRounds: number;
  hostAgentId: string;
  status: MeetingStatus;
  // 未开始时为空字符串 ""。
  currentPhaseKey: PhaseKey | "";
  summary: string;
  keyPoints: string[];
  decisions: string[];
  unresolvedIssues: UnresolvedIssue[];
  completionCheck: CompletionCheckItem[];
  createdAt: string;
  startedAt?: string;
  endedAt?: string;
}

export interface MeetingParticipant {
  id: string;
  meetingId: string;
  // 自动生成角色模式下为空字符串 ""。
  agentId: string;
  name: string;
  role: string;
  responsibilities: string;
  systemPrompt: string;
  speakOrder: number;
  roleSource: RoleSource;
}

export interface MeetingTool {
  id: string;
  meetingId: string;
  // 原 Agent 已删除时为空字符串 ""。
  agentId: string;
  name: string;
  role: string;
  responsibilities: string;
  systemPrompt: string;
  toolType: string;
  toolConfig: Record<string, unknown>;
  model: string;
  temperature: number;
  orderIndex: number;
  createdAt: string;
}

export interface MeetingPhase {
  id: string;
  meetingId: string;
  phaseKey: PhaseKey;
  phaseName: string;
  orderIndex: number;
  goal: string;
  instructions: string;
  status: PhaseStatus;
  artifact?: PhaseArtifact;
  startedAt?: string;
  endedAt?: string;
}

export interface Message {
  id: string;
  meetingId: string;
  phaseKey: PhaseKey;
  phaseIndex: number;
  round: number;
  senderType: SenderType;
  // 系统消息或原 Agent 已删除时为空字符串 ""。
  senderAgentId: string;
  senderName: string;
  role: string;
  content: string;
  createdAt: string;
}

export interface ActionItem {
  id: string;
  meetingId: string;
  title: string;
  description: string;
  // 未分配或原 Agent 已删除时为空字符串 ""。
  assigneeAgentId: string;
  priority: Priority;
  status: ActionItemStatus;
  createdAt: string;
  updatedAt: string;
}

export interface MeetingDetail extends Meeting {
  participants: MeetingParticipant[];
  tools: MeetingTool[];
  phases: MeetingPhase[];
  messages: Message[];
  actionItems: ActionItem[];
}

// ---------------------------------------------------------------------------
// REST 请求 / 响应类型（internal/server/api、internal/server/core）
// ---------------------------------------------------------------------------

// Agent 创建与更新共用（internal/server/api/agents.go agentRequest）。
export interface AgentRequest {
  name: string;
  role: string;
  responsibilities: string;
  systemPrompt: string;
  model?: string;
  temperature?: number;
  toolType?: string;
  toolConfig?: Record<string, unknown>;
}

// 环境创建与更新共用（internal/server/api/environments.go environmentRequest）。
export interface EnvironmentRequest {
  name: string;
  description: string;
}

export interface AddMemberRequest {
  agentId: string;
  roleInEnv?: string;
}

export interface CreateMeetingRequest {
  topic: string;
  agenda?: string;
  protocol?: Protocol;
  roleMode?: RoleMode;
  autoRoleCount?: number;
  participantAgentIds?: string[];
  hostAgentId?: string;
  phaseRounds?: number;
  toolAgentIds?: string[];
}

export interface AgentsResponse {
  agents: Agent[];
}

export interface EnvironmentsResponse {
  environments: Environment[];
}

export interface EnvironmentDetailResponse {
  environment: Environment;
  members: EnvironmentMember[];
  meetings: Meeting[];
}

export interface MeetingsResponse {
  meetings: Meeting[];
}

export interface ActionItemsResponse {
  actionItems: ActionItem[];
}

// 会议状态操作（start / stop / confirm / retry-summary）的通用返回。
export interface OkResponse {
  ok: boolean;
}

// 确认开工时可编辑的待办项（internal/server/core/engine.go ConfirmActionItem）。
export interface ConfirmActionItem {
  id: string;
  title: string;
  description: string;
  assigneeAgentId: string;
  priority: Priority;
}

// 确认开工提交内容（internal/server/core/engine.go ConfirmPayload）。
export interface ConfirmPayload {
  summary?: string;
  keyPoints?: string[];
  decisions?: string[];
  unresolvedIssues?: UnresolvedIssue[];
  actionItems?: ConfirmActionItem[];
}

// 统一错误响应结构。
export interface ApiErrorBody {
  code: ApiErrorCode;
  message: string;
}

export interface ApiError {
  error: ApiErrorBody;
}

// 导出（AgendaFlow 风格 JSON）响应。
export interface ExportTask {
  topic: string;
  agenda: string;
}

export interface ExportPhaseArtifact {
  phaseKey: PhaseKey;
  phaseName: string;
  orderIndex: number;
  status: PhaseStatus;
  artifact: PhaseArtifact | null;
}

export interface ExportFinalAnswer {
  summary: string;
  keyPoints: string[];
  decisions: string[];
  actionItems: ActionItem[];
}

export interface ExportResponse {
  task: ExportTask;
  protocol: Protocol;
  routingJustification: string;
  roles: MeetingParticipant[];
  tools: MeetingTool[];
  phaseArtifacts: ExportPhaseArtifact[];
  unresolvedIssues: UnresolvedIssue[];
  completionCheck: CompletionCheckItem[];
  finalAnswer: ExportFinalAnswer;
  transcript: Message[];
}

// ---------------------------------------------------------------------------
// WebSocket 消息类型（internal/protocol/messages.go）
// ---------------------------------------------------------------------------

export const WS_CLIENT_MESSAGE_TYPES = {
  Subscribe: "subscribe",
  Unsubscribe: "unsubscribe",
} as const;
export type WSClientMessageType =
  (typeof WS_CLIENT_MESSAGE_TYPES)[keyof typeof WS_CLIENT_MESSAGE_TYPES];

export const WS_EVENT_TYPES = {
  MeetingStatus: "meeting.status",
  MeetingPhase: "meeting.phase",
  PhaseArtifact: "phase.artifact",
  MessageDelta: "message.delta",
  MessageCreated: "message.created",
  ToolStatus: "tool.status",
  MeetingSummary: "meeting.summary",
  ActionItemsUpdated: "action_items.updated",
  Error: "error",
} as const;
export type WSEventType = (typeof WS_EVENT_TYPES)[keyof typeof WS_EVENT_TYPES];

// 客户端 → 服务端。
export interface ClientMessage {
  type: WSClientMessageType;
  meetingId: string;
}

export interface MeetingStatusEvent {
  type: "meeting.status";
  meetingId: string;
  status: MeetingStatus;
  currentPhaseKey?: PhaseKey;
}

export interface MeetingPhaseEvent {
  type: "meeting.phase";
  meetingId: string;
  phaseKey: PhaseKey;
  phaseIndex: number;
  phaseName: string;
  status: PhaseStatus;
}

export interface PhaseArtifactEvent {
  type: "phase.artifact";
  meetingId: string;
  phaseKey: PhaseKey;
  artifact: PhaseArtifact;
}

export interface MessageDeltaEvent {
  type: "message.delta";
  meetingId: string;
  messageId: string;
  agentId: string;
  phaseKey: PhaseKey;
  phaseIndex: number;
  round: number;
  delta: string;
}

export interface MessageCreatedEvent {
  type: "message.created";
  meetingId: string;
  message: Message;
}

export interface ToolStatusEvent {
  type: "tool.status";
  meetingId: string;
  phaseKey: PhaseKey;
  agentId: string;
  name: string;
  toolType: string;
  capability: string;
  status: ToolStatus;
  error?: string;
}

export interface MeetingSummaryEvent {
  type: "meeting.summary";
  meetingId: string;
  summary: string;
  keyPoints: string[];
  decisions: string[];
  unresolvedIssues: UnresolvedIssue[];
  completionCheck: CompletionCheckItem[];
  actionItems: ActionItem[];
}

export interface ActionItemsUpdatedEvent {
  type: "action_items.updated";
  meetingId: string;
  actionItems: ActionItem[];
}

export interface ErrorEvent {
  type: "error";
  meetingId: string;
  message: string;
}

// 服务端 → 客户端事件（按 type 区分的可辨识联合）。
export type ServerEvent =
  | MeetingStatusEvent
  | MeetingPhaseEvent
  | PhaseArtifactEvent
  | MessageDeltaEvent
  | MessageCreatedEvent
  | ToolStatusEvent
  | MeetingSummaryEvent
  | ActionItemsUpdatedEvent
  | ErrorEvent;
