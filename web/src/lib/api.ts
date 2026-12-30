import type {
  ActionItem,
  ActionItemStatus,
  ActionItemsResponse,
  AddMemberRequest,
  Agent,
  AgentRequest,
  AgentsResponse,
  ConfigField,
  ConfirmPayload,
  CreateMeetingRequest,
  Environment,
  EnvironmentDetailResponse,
  EnvironmentMember,
  EnvironmentRequest,
  EnvironmentsResponse,
  ExportResponse,
  MeetingDetail,
  MeetingTool,
  ToolCapability,
  ToolPreset,
  ToolTypeDescriptor,
  ToolTypesResponse,
  MeetingParticipant,
  OkResponse,
  Protocol,
  ProtocolSource,
  RoleMode,
  RoleSource,
  UnresolvedIssue,
  PhaseKey,
  PhaseStatus,
  SenderType,
  Priority,
} from "./protocol";

function trimTrailingSlash(value: string): string {
  return value.replace(/\/+$/, "");
}

export const API_BASE = trimTrailingSlash(
  process.env.NEXT_PUBLIC_API_BASE ?? "http://localhost:8080",
);

export class ApiClientError extends Error {
  readonly code: string;
  readonly status: number;

  constructor(message: string, code: string, status: number) {
    super(message);
    this.name = "ApiClientError";
    this.code = code;
    this.status = status;
  }
}

export function getErrorMessage(error: unknown): string {
  if (error instanceof ApiClientError) {
    return error.message;
  }
  if (error instanceof Error && error.message) {
    return error.message;
  }
  return "操作失败，请重试";
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null;
}

function parseErrorPayload(value: unknown): { code: string; message: string } | null {
  if (!isRecord(value)) {
    return null;
  }
  const nested = value.error;
  if (!isRecord(nested)) {
    return null;
  }
  const code = typeof nested.code === "string" ? nested.code : "UNKNOWN";
  const message = typeof nested.message === "string" ? nested.message : "";
  if (!message) {
    return null;
  }
  return { code, message };
}

async function requestRaw(path: string, init?: RequestInit): Promise<Response> {
  const hasBody = init?.body !== undefined && init?.body !== null;
  let response: Response;
  try {
    response = await fetch(`${API_BASE}${path}`, {
      ...init,
      headers: hasBody ? { "Content-Type": "application/json" } : undefined,
    });
  } catch {
    throw new ApiClientError("无法连接服务，请确认服务已启动后重试", "NETWORK", 0);
  }
  if (!response.ok) {
    let body: unknown = null;
    try {
      body = await response.json();
    } catch {
      body = null;
    }
    const parsed = parseErrorPayload(body);
    const fallback =
      response.status === 404
        ? "资源不存在或已删除"
        : `请求失败（HTTP ${response.status}）`;
    throw new ApiClientError(
      parsed?.message ?? fallback,
      parsed?.code ?? "HTTP_ERROR",
      response.status,
    );
  }
  return response;
}

async function requestJson<T>(path: string, init?: RequestInit): Promise<T> {
  const response = await requestRaw(path, init);
  const text = await response.text();
  if (!text.trim()) {
    return undefined as T;
  }
  try {
    return JSON.parse(text) as T;
  } catch {
    throw new ApiClientError("服务端响应格式错误", "BAD_RESPONSE", response.status);
  }
}

function jsonInit(method: string, body: unknown): RequestInit {
  return {
    method,
    body: JSON.stringify(body),
  };
}

// 运行时兜底：即使服务端返回 null/缺字段，也保证数组字段可用。
function normalizeMeetingDetail(raw: MeetingDetail): MeetingDetail {
  const meeting = raw as MeetingDetail & {
    protocol?: Protocol;
    protocolSource?: ProtocolSource;
    roleMode?: RoleMode;
    currentPhaseKey?: PhaseKey | "";
  };
  return {
    ...meeting,
    keyPoints: raw.keyPoints ?? [],
    decisions: raw.decisions ?? [],
    unresolvedIssues: raw.unresolvedIssues ?? [],
    completionCheck: raw.completionCheck ?? [],
    participants: (raw.participants ?? []) as MeetingParticipant[],
    tools: (raw.tools ?? []) as MeetingTool[],
    phases: raw.phases ?? [],
    messages: raw.messages ?? [],
    actionItems: raw.actionItems ?? [],
    currentPhaseKey: raw.currentPhaseKey ?? "",
  };
}

function normalizeParticipantFields(participant: MeetingParticipant): MeetingParticipant {
  return {
    ...participant,
    roleSource: (participant.roleSource ?? "agent") as RoleSource,
  };
}

function normalizeMessageFields(message: MeetingDetail["messages"][number]): MeetingDetail["messages"][number] {
  return {
    ...message,
    senderType: (message.senderType ?? "agent") as SenderType,
    senderAgentId: message.senderAgentId ?? "",
  };
}

function normalizeMeetingToolFields(tool: MeetingTool): MeetingTool {
  const toolType =
    typeof tool.toolType === "string" && tool.toolType.trim() ? tool.toolType : "llm";
  return {
    ...tool,
    id: tool.id ?? "",
    meetingId: tool.meetingId ?? "",
    agentId: tool.agentId ?? "",
    name: tool.name ?? "",
    role: tool.role ?? "",
    responsibilities: tool.responsibilities ?? "",
    systemPrompt: tool.systemPrompt ?? "",
    toolType,
    toolConfig: asRecord(tool.toolConfig),
    model: tool.model ?? "",
    temperature: typeof tool.temperature === "number" ? tool.temperature : 0,
    orderIndex: typeof tool.orderIndex === "number" ? tool.orderIndex : 0,
    createdAt: tool.createdAt ?? "",
  };
}

function normalizeMeetingDetailDeep(raw: MeetingDetail): MeetingDetail {
  const detail = normalizeMeetingDetail(raw);
  return {
    ...detail,
    participants: detail.participants.map(normalizeParticipantFields),
    tools: detail.tools.map(normalizeMeetingToolFields),
    messages: detail.messages.map(normalizeMessageFields),
    actionItems: detail.actionItems.map((item) => ({
      ...item,
      assigneeAgentId: item.assigneeAgentId ?? "",
      priority: (item.priority ?? "medium") as Priority,
      status: (item.status ?? "PENDING_CONFIRM") as ActionItemStatus,
    })),
    phases: detail.phases.map((phase) => ({
      ...phase,
      status: (phase.status ?? "PENDING") as PhaseStatus,
    })),
    unresolvedIssues: detail.unresolvedIssues.map((issue) => ({
      ...issue,
      phaseKey: (issue.phaseKey ?? "frame") as UnresolvedIssue["phaseKey"],
    })),
  };
}

function asRecord(value: unknown): Record<string, unknown> {
  if (typeof value === "object" && value !== null && !Array.isArray(value)) {
    return value as Record<string, unknown>;
  }
  return {};
}

function normalizeAgent(raw: Agent): Agent {
  const toolType =
    typeof raw.toolType === "string" && raw.toolType.trim() ? raw.toolType : "llm";
  return {
    ...raw,
    toolType,
    toolConfig: asRecord(raw.toolConfig),
  };
}

function normalizeConfigField(raw: ConfigField): ConfigField {
  const key = typeof raw.key === "string" ? raw.key : "";
  const label =
    typeof raw.label === "string" && raw.label.trim() ? raw.label : key;
  const kind =
    typeof raw.kind === "string" && raw.kind ? raw.kind : "string";
  const field: ConfigField = { key, label, kind };
  if (typeof raw.placeholder === "string") {
    field.placeholder = raw.placeholder;
  }
  if (typeof raw.help === "string") {
    field.help = raw.help;
  }
  if (typeof raw.required === "boolean") {
    field.required = raw.required;
  }
  if (raw.default !== undefined) {
    field.default = raw.default;
  }
  if (Array.isArray(raw.options)) {
    field.options = raw.options.filter(
      (option): option is string => typeof option === "string",
    );
  }
  return field;
}

function normalizeToolPreset(raw: ToolPreset): ToolPreset {
  return {
    name: typeof raw.name === "string" ? raw.name : "",
    description: typeof raw.description === "string" ? raw.description : "",
    config: asRecord(raw.config),
  };
}

function normalizeToolCapability(raw: ToolCapability): ToolCapability {
  return {
    name: typeof raw.name === "string" ? raw.name : "",
    description: typeof raw.description === "string" ? raw.description : "",
    inputSchema: asRecord(raw.inputSchema),
  };
}

function normalizeToolTypeDescriptor(raw: ToolTypeDescriptor): ToolTypeDescriptor {
  const type = typeof raw.type === "string" ? raw.type : "";
  return {
    type,
    label: typeof raw.label === "string" && raw.label.trim() ? raw.label : type,
    description: typeof raw.description === "string" ? raw.description : "",
    builtin: Boolean(raw.builtin),
    configFields: Array.isArray(raw.configFields)
      ? raw.configFields.map(normalizeConfigField).filter((field) => field.key !== "")
      : [],
    defaultConfig: asRecord(raw.defaultConfig),
    presets: Array.isArray(raw.presets)
      ? raw.presets.map(normalizeToolPreset)
      : [],
    capabilities: Array.isArray(raw.capabilities)
      ? raw.capabilities.map(normalizeToolCapability)
      : [],
  };
}

export interface ListActionItemsFilter {
  status?: ActionItemStatus | "";
}

export const api = {
  async listAgents(): Promise<Agent[]> {
    const data = await requestJson<AgentsResponse>("/api/agents");
    return (data.agents ?? []).map(normalizeAgent);
  },

  async getAgent(id: string): Promise<Agent> {
    const data = await requestJson<Agent>(`/api/agents/${encodeURIComponent(id)}`);
    return normalizeAgent(data);
  },

  async createAgent(req: AgentRequest): Promise<Agent> {
    const data = await requestJson<Agent>("/api/agents", jsonInit("POST", req));
    return normalizeAgent(data);
  },

  async updateAgent(id: string, req: AgentRequest): Promise<Agent> {
    const data = await requestJson<Agent>(
      `/api/agents/${encodeURIComponent(id)}`,
      jsonInit("PUT", req),
    );
    return normalizeAgent(data);
  },

  async listToolTypes(): Promise<ToolTypesResponse> {
    const data = await requestJson<ToolTypesResponse>("/api/tool-types");
    const rawList =
      data && Array.isArray(data.toolTypes) ? data.toolTypes : [];
    return {
      toolTypes: rawList
        .map(normalizeToolTypeDescriptor)
        .filter((descriptor) => descriptor.type !== ""),
    };
  },

  async deleteAgent(id: string): Promise<void> {
    await requestRaw(`/api/agents/${encodeURIComponent(id)}`, { method: "DELETE" });
  },

  async listEnvironments(): Promise<Environment[]> {
    const data = await requestJson<EnvironmentsResponse>("/api/environments");
    return data.environments ?? [];
  },

  async createEnvironment(req: EnvironmentRequest): Promise<Environment> {
    return requestJson<Environment>(
      "/api/environments",
      jsonInit("POST", req),
    );
  },

  async getEnvironment(id: string): Promise<EnvironmentDetailResponse> {
    const data = await requestJson<EnvironmentDetailResponse>(
      `/api/environments/${encodeURIComponent(id)}`,
    );
    return {
      environment: data.environment,
      members: data.members ?? [],
      meetings: data.meetings ?? [],
    };
  },

  async updateEnvironment(id: string, req: EnvironmentRequest): Promise<Environment> {
    return requestJson<Environment>(
      `/api/environments/${encodeURIComponent(id)}`,
      jsonInit("PUT", req),
    );
  },

  async deleteEnvironment(id: string): Promise<void> {
    await requestRaw(`/api/environments/${encodeURIComponent(id)}`, {
      method: "DELETE",
    });
  },

  async addEnvironmentMember(
    environmentId: string,
    req: AddMemberRequest,
  ): Promise<EnvironmentMember> {
    return requestJson<EnvironmentMember>(
      `/api/environments/${encodeURIComponent(environmentId)}/agents`,
      jsonInit("POST", req),
    );
  },

  async removeEnvironmentMember(
    environmentId: string,
    agentId: string,
  ): Promise<void> {
    await requestRaw(
      `/api/environments/${encodeURIComponent(environmentId)}/agents/${encodeURIComponent(agentId)}`,
      { method: "DELETE" },
    );
  },

  async createMeeting(
    environmentId: string,
    req: CreateMeetingRequest,
  ): Promise<MeetingDetail> {
    const data = await requestJson<MeetingDetail>(
      `/api/environments/${encodeURIComponent(environmentId)}/meetings`,
      jsonInit("POST", req),
    );
    return normalizeMeetingDetailDeep(data);
  },

  async getMeeting(id: string): Promise<MeetingDetail> {
    const data = await requestJson<MeetingDetail>(
      `/api/meetings/${encodeURIComponent(id)}`,
    );
    return normalizeMeetingDetailDeep(data);
  },

  async deleteMeeting(id: string): Promise<void> {
    await requestRaw(`/api/meetings/${encodeURIComponent(id)}`, {
      method: "DELETE",
    });
  },

  async exportMeeting(id: string): Promise<ExportResponse> {
    return requestJson<ExportResponse>(
      `/api/meetings/${encodeURIComponent(id)}/export`,
    );
  },

  async startMeeting(id: string): Promise<OkResponse> {
    return requestJson<OkResponse>(
      `/api/meetings/${encodeURIComponent(id)}/start`,
      { method: "POST" },
    );
  },

  async stopMeeting(id: string): Promise<OkResponse> {
    return requestJson<OkResponse>(
      `/api/meetings/${encodeURIComponent(id)}/stop`,
      { method: "POST" },
    );
  },

  async retrySummary(id: string): Promise<OkResponse> {
    return requestJson<OkResponse>(
      `/api/meetings/${encodeURIComponent(id)}/retry-summary`,
      { method: "POST" },
    );
  },

  async confirmMeeting(id: string, payload: ConfirmPayload): Promise<OkResponse> {
    return requestJson<OkResponse>(
      `/api/meetings/${encodeURIComponent(id)}/confirm`,
      jsonInit("POST", payload),
    );
  },

  async listActionItems(filter?: ListActionItemsFilter): Promise<ActionItem[]> {
    const status = filter?.status ?? "";
    const query = status ? `?status=${encodeURIComponent(status)}` : "";
    const data = await requestJson<ActionItemsResponse>(`/api/action-items${query}`);
    return (data.actionItems ?? []).map((item) => ({
      ...item,
      assigneeAgentId: item.assigneeAgentId ?? "",
    }));
  },
};
