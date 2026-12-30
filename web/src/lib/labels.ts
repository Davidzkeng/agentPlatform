import type {
  ActionItemStatus,
  MeetingStatus,
  PhaseKey,
  PhaseStatus,
  Priority,
  Protocol,
  RoleMode,
  RoleSource,
  ToolStatus,
  ToolTypeDescriptor,
  UnresolvedIssueStatus,
} from "./protocol";

export type BadgeTone =
  | "neutral"
  | "accent"
  | "info"
  | "success"
  | "warning"
  | "danger";

// 状态徽标文案以 PRD §4 验收基线为准（中文 + 原始枚举值）。
export const MEETING_STATUS_TEXT: Record<MeetingStatus, string> = {
  DRAFT: "草稿",
  RUNNING: "进行中",
  SUMMARIZING: "总结中",
  AWAITING_CONFIRMATION: "待确认",
  CONFIRMED: "已开工",
  FAILED: "失败",
};

export const MEETING_STATUS_TONE: Record<MeetingStatus, BadgeTone> = {
  DRAFT: "neutral",
  RUNNING: "accent",
  SUMMARIZING: "info",
  AWAITING_CONFIRMATION: "warning",
  CONFIRMED: "success",
  FAILED: "danger",
};

export const PROTOCOL_TEXT: Record<Protocol, string> = {
  planning: "计划",
  problem_solving: "问题解决",
  verification: "核验",
  decision_selection: "决策选择",
};

export const PROTOCOL_ORDER: readonly Protocol[] = [
  "planning",
  "problem_solving",
  "verification",
  "decision_selection",
];

export const PHASE_STATUS_TEXT: Record<PhaseStatus, string> = {
  PENDING: "待开始",
  RUNNING: "进行中",
  DONE: "已完成",
  SKIPPED: "已跳过",
};

export const PHASE_STATUS_TONE: Record<PhaseStatus, BadgeTone> = {
  PENDING: "neutral",
  RUNNING: "accent",
  DONE: "success",
  SKIPPED: "warning",
};

export const PHASE_KEY_TEXT: Record<PhaseKey, string> = {
  frame: "框定",
  propose: "提案",
  challenge: "质询",
  converge: "收敛",
};

export const ACTION_ITEM_STATUS_TEXT: Record<ActionItemStatus, string> = {
  PENDING_CONFIRM: "待确认",
  OPEN: "已开工",
  IN_PROGRESS: "进行中",
  DONE: "已完成",
};

export const ACTION_ITEM_STATUS_TONE: Record<ActionItemStatus, BadgeTone> = {
  PENDING_CONFIRM: "warning",
  OPEN: "success",
  IN_PROGRESS: "accent",
  DONE: "neutral",
};

export const PRIORITY_TEXT: Record<Priority, string> = {
  high: "高",
  medium: "中",
  low: "低",
};

export const PRIORITY_TONE: Record<Priority, BadgeTone> = {
  high: "danger",
  medium: "warning",
  low: "neutral",
};

export const ISSUE_STATUS_TEXT: Record<UnresolvedIssueStatus, string> = {
  open: "未解决",
  resolved: "已解决",
};

export const ROLE_MODE_TEXT: Record<RoleMode, string> = {
  manual: "手动选择环境成员",
  auto: "自动生成互补角色",
};

export const ROLE_SOURCE_TEXT: Record<RoleSource, string> = {
  agent: "Agent",
  generated: "自动生成",
};

export const TOOL_STATUS_TEXT: Record<ToolStatus, string> = {
  running: "调用中",
  done: "已完成",
  failed: "调用失败",
};

export const TOOL_STATUS_TONE: Record<ToolStatus, BadgeTone> = {
  running: "accent",
  done: "success",
  failed: "danger",
};

export const TOOL_TYPE_LABELS: Record<string, string> = {
  llm: "平台模型",
  cli: "CLI 子进程",
  http: "HTTP 模型服务",
  remote: "外部工具服务",
};

// 优先使用服务端描述符 label，其次内置中文映射，未知类型回退原始值。
export function toolTypeLabel(
  toolType: string,
  descriptors?: readonly ToolTypeDescriptor[],
): string {
  const normalized = toolType.trim();
  if (!normalized) {
    return TOOL_TYPE_LABELS.llm;
  }
  const descriptor = descriptors?.find((item) => item.type === normalized);
  if (descriptor && descriptor.label.trim()) {
    return descriptor.label;
  }
  return TOOL_TYPE_LABELS[normalized] ?? normalized;
}

function pad(value: number): string {
  return value < 10 ? `0${value}` : String(value);
}

export function formatDateTime(value?: string): string {
  if (!value) {
    return "—";
  }
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) {
    return value;
  }
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())} ${pad(date.getHours())}:${pad(date.getMinutes())}`;
}

export function formatTime(value?: string): string {
  if (!value) {
    return "";
  }
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) {
    return "";
  }
  return `${pad(date.getHours())}:${pad(date.getMinutes())}:${pad(date.getSeconds())}`;
}
