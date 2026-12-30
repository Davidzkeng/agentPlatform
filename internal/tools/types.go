package tools

import (
	"context"
	"encoding/json"
)

// ConfigField.Kind 支持的字段类型（驱动前端通用配置表单）。
const (
	ConfigFieldKindString  = "string"
	ConfigFieldKindText    = "text"
	ConfigFieldKindNumber  = "number"
	ConfigFieldKindBoolean = "boolean"
	ConfigFieldKindSelect  = "select"
	ConfigFieldKindJSON    = "json"
)

// Plugin 是编译期注册的工具插件，无状态，可校验配置并按 Agent 快照构建 Tool。
type Plugin interface {
	Descriptor() Descriptor
	ValidateConfig(raw json.RawMessage) (normalized json.RawMessage, err error)
	Build(spec AgentSpec) (Tool, error)
}

// Tool 是按 Agent 快照/配置构建的可调用工具实例。
type Tool interface {
	Capabilities() []Capability
	Invoke(ctx context.Context, req Invocation) (Result, error)
}

// Descriptor 描述插件类型、配置字段、预设与默认能力，供 GET /api/tool-types 与前端动态渲染使用。
type Descriptor struct {
	Type          string          `json:"type"`
	Label         string          `json:"label"`
	Description   string          `json:"description"`
	Builtin       bool            `json:"builtin"`
	ConfigFields  []ConfigField   `json:"configFields"`
	DefaultConfig json.RawMessage `json:"defaultConfig"`
	Presets       []Preset        `json:"presets"`
	Capabilities  []Capability    `json:"capabilities"`
}

// ConfigField 描述一个插件配置字段。
type ConfigField struct {
	Key         string   `json:"key"`
	Label       string   `json:"label"`
	Kind        string   `json:"kind"`
	Placeholder string   `json:"placeholder,omitempty"`
	Help        string   `json:"help,omitempty"`
	Required    bool     `json:"required,omitempty"`
	Default     any      `json:"default,omitempty"`
	Options     []string `json:"options,omitempty"`
}

// Preset 是一组可快速填充的配置预设（如 Codex CLI / Trae CLI）。
type Preset struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Config      json.RawMessage `json:"config"`
}

// Capability 是工具可被调用的能力声明。
type Capability struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

// AgentSpec 是构建/调用工具时的 Agent 快照。
type AgentSpec struct {
	AgentID          string          `json:"agentId"`
	Name             string          `json:"name"`
	Role             string          `json:"role"`
	Responsibilities string          `json:"responsibilities"`
	SystemPrompt     string          `json:"systemPrompt"`
	ToolType         string          `json:"toolType"`
	ToolConfig       json.RawMessage `json:"toolConfig"`
	Model            string          `json:"model"`
	Temperature      float64         `json:"temperature"`
}

// TranscriptEntry 是传给工具的一段会议发言摘要。
type TranscriptEntry struct {
	SenderType string `json:"senderType,omitempty"`
	SenderName string `json:"senderName,omitempty"`
	Role       string `json:"role,omitempty"`
	Content    string `json:"content"`
	PhaseKey   string `json:"phaseKey,omitempty"`
	Round      int    `json:"round,omitempty"`
}

// PhaseArtifactSummary 是传给工具的阶段产物摘要。
type PhaseArtifactSummary struct {
	PhaseKey         string   `json:"phaseKey"`
	PhaseName        string   `json:"phaseName,omitempty"`
	Summary          string   `json:"summary"`
	KeyFindings      []string `json:"keyFindings,omitempty"`
	Decisions        []string `json:"decisions,omitempty"`
	UnresolvedIssues []string `json:"unresolvedIssues,omitempty"`
}

// CallContext 是工具调用时携带的会议上下文。
type CallContext struct {
	MeetingID        string                 `json:"meetingId"`
	Topic            string                 `json:"topic"`
	Agenda           string                 `json:"agenda"`
	Protocol         string                 `json:"protocol"`
	PhaseKey         string                 `json:"phaseKey"`
	PhaseName        string                 `json:"phaseName"`
	Goal             string                 `json:"goal"`
	Instructions     string                 `json:"instructions"`
	Transcript       []TranscriptEntry      `json:"transcript"`
	PriorArtifacts   []PhaseArtifactSummary `json:"priorArtifacts"`
	UnresolvedIssues []string               `json:"unresolvedIssues"`
}

// Invocation 是一次能力调用请求。
type Invocation struct {
	Capability string          `json:"capability"`
	Arguments  json.RawMessage `json:"arguments"`
	Agent      AgentSpec       `json:"agent"`
	Context    CallContext     `json:"context"`
}

// Result 是能力调用结果。
type Result struct {
	Text string          `json:"text"`
	Data json.RawMessage `json:"data,omitempty"`
}
