package store

import (
	"encoding/json"
	"time"
)

// 会议状态（MeetingStatus）。
const (
	MeetingStatusDraft                = "DRAFT"
	MeetingStatusRunning              = "RUNNING"
	MeetingStatusSummarizing          = "SUMMARIZING"
	MeetingStatusAwaitingConfirmation = "AWAITING_CONFIRMATION"
	MeetingStatusConfirmed            = "CONFIRMED"
	MeetingStatusFailed               = "FAILED"
)

// 会议协议（Protocol）。
const (
	ProtocolPlanning          = "planning"
	ProtocolProblemSolving    = "problem_solving"
	ProtocolVerification      = "verification"
	ProtocolDecisionSelection = "decision_selection"
)

// 协议来源（ProtocolSource）。
const (
	ProtocolSourceAuto   = "auto"
	ProtocolSourceManual = "manual"
)

// 角色模式（RoleMode）。
const (
	RoleModeManual = "manual"
	RoleModeAuto   = "auto"
)

// 参与人角色来源（RoleSource）。
const (
	RoleSourceAgent     = "agent"
	RoleSourceGenerated = "generated"
)

// 阶段状态（PhaseStatus）。
const (
	PhaseStatusPending = "PENDING"
	PhaseStatusRunning = "RUNNING"
	PhaseStatusDone    = "DONE"
	PhaseStatusSkipped = "SKIPPED"
)

// 消息发送人类型（SenderType）。
const (
	SenderTypeAgent  = "agent"
	SenderTypeSystem = "system"
	SenderTypeTool   = "tool"
)

// 待办状态（ActionItemStatus）。
const (
	ActionItemStatusPendingConfirm = "PENDING_CONFIRM"
	ActionItemStatusOpen           = "OPEN"
	ActionItemStatusInProgress     = "IN_PROGRESS"
	ActionItemStatusDone           = "DONE"
)

// 待办优先级（Priority）。
const (
	PriorityHigh   = "high"
	PriorityMedium = "medium"
	PriorityLow    = "low"
)

// 未决问题状态。
const (
	UnresolvedIssueStatusOpen     = "open"
	UnresolvedIssueStatusResolved = "resolved"
)

// Agent 是可复用的智能体角色。
type Agent struct {
	ID               string          `json:"id"`
	Name             string          `json:"name"`
	Role             string          `json:"role"`
	Responsibilities string          `json:"responsibilities"`
	SystemPrompt     string          `json:"systemPrompt"`
	Model            string          `json:"model"`
	Temperature      float64         `json:"temperature"`
	ToolType         string          `json:"toolType"`
	ToolConfig       json.RawMessage `json:"toolConfig"`
	CreatedAt        time.Time       `json:"createdAt"`
	UpdatedAt        time.Time       `json:"updatedAt"`
}

// Environment 对应现实空间/场合，包含成员与会议。
type Environment struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

// EnvironmentMember 是环境与 Agent 的关联。
type EnvironmentMember struct {
	EnvironmentID string    `json:"environmentId"`
	AgentID       string    `json:"agentId"`
	RoleInEnv     string    `json:"roleInEnv"`
	JoinedAt      time.Time `json:"joinedAt"`
	Agent         *Agent    `json:"agent,omitempty"`
}

// UnresolvedIssue 是阶段产物或总结中暴露但尚未解决的问题。
type UnresolvedIssue struct {
	ID       string `json:"id"`
	Text     string `json:"text"`
	PhaseKey string `json:"phaseKey"`
	Status   string `json:"status"`
}

// CompletionCheckItem 是完成检查项及评估结果。
type CompletionCheckItem struct {
	Item   string `json:"item"`
	Passed bool   `json:"passed"`
	Note   string `json:"note"`
}

// PhaseArtifact 是每个阶段结束时的结构化中间产物。
type PhaseArtifact struct {
	Summary          string   `json:"summary"`
	KeyFindings      []string `json:"keyFindings"`
	Decisions        []string `json:"decisions"`
	UnresolvedIssues []string `json:"unresolvedIssues"`
	Error            string   `json:"error,omitempty"`
}

// Meeting 是环境内发起的一次讨论。
type Meeting struct {
	ID               string                `json:"id"`
	EnvironmentID    string                `json:"environmentId"`
	Topic            string                `json:"topic"`
	Agenda           string                `json:"agenda"`
	Protocol         string                `json:"protocol"`
	ProtocolReason   string                `json:"protocolReason"`
	ProtocolSource   string                `json:"protocolSource"`
	RoleMode         string                `json:"roleMode"`
	AutoRoleCount    int                   `json:"autoRoleCount"`
	PhaseRounds      int                   `json:"phaseRounds"`
	HostAgentID      string                `json:"hostAgentId"`
	Status           string                `json:"status"`
	CurrentPhaseKey  string                `json:"currentPhaseKey"`
	Summary          string                `json:"summary"`
	KeyPoints        []string              `json:"keyPoints"`
	Decisions        []string              `json:"decisions"`
	UnresolvedIssues []UnresolvedIssue     `json:"unresolvedIssues"`
	CompletionCheck  []CompletionCheckItem `json:"completionCheck"`
	CreatedAt        time.Time             `json:"createdAt"`
	StartedAt        *time.Time            `json:"startedAt,omitempty"`
	EndedAt          *time.Time            `json:"endedAt,omitempty"`
}

// MeetingParticipant 是会议参与人快照，不受后续 Agent 编辑或删除影响。
type MeetingParticipant struct {
	ID               string `json:"id"`
	MeetingID        string `json:"meetingId"`
	AgentID          string `json:"agentId"`
	Name             string `json:"name"`
	Role             string `json:"role"`
	Responsibilities string `json:"responsibilities"`
	SystemPrompt     string `json:"systemPrompt"`
	SpeakOrder       int    `json:"speakOrder"`
	RoleSource       string `json:"roleSource"`
}

// MeetingTool 是会议工具快照，不受后续 Agent 编辑或删除影响。
type MeetingTool struct {
	ID               string          `json:"id"`
	MeetingID        string          `json:"meetingId"`
	AgentID          string          `json:"agentId"`
	Name             string          `json:"name"`
	Role             string          `json:"role"`
	Responsibilities string          `json:"responsibilities"`
	SystemPrompt     string          `json:"systemPrompt"`
	ToolType         string          `json:"toolType"`
	ToolConfig       json.RawMessage `json:"toolConfig"`
	Model            string          `json:"model"`
	Temperature      float64         `json:"temperature"`
	OrderIndex       int             `json:"orderIndex"`
	CreatedAt        time.Time       `json:"createdAt"`
}

// MeetingPhase 是协议的一个阶段及其说明快照。
type MeetingPhase struct {
	ID           string         `json:"id"`
	MeetingID    string         `json:"meetingId"`
	PhaseKey     string         `json:"phaseKey"`
	PhaseName    string         `json:"phaseName"`
	OrderIndex   int            `json:"orderIndex"`
	Goal         string         `json:"goal"`
	Instructions string         `json:"instructions"`
	Status       string         `json:"status"`
	Artifact     *PhaseArtifact `json:"artifact,omitempty"`
	StartedAt    *time.Time     `json:"startedAt,omitempty"`
	EndedAt      *time.Time     `json:"endedAt,omitempty"`
}

// Message 是会议中的一条发言（Agent 或系统）。
type Message struct {
	ID            string    `json:"id"`
	MeetingID     string    `json:"meetingId"`
	PhaseKey      string    `json:"phaseKey"`
	PhaseIndex    int       `json:"phaseIndex"`
	Round         int       `json:"round"`
	SenderType    string    `json:"senderType"`
	SenderAgentID string    `json:"senderAgentId"`
	SenderName    string    `json:"senderName"`
	Role          string    `json:"role"`
	Content       string    `json:"content"`
	CreatedAt     time.Time `json:"createdAt"`
}

// ActionItem 是会议产出的待办/开工任务。
type ActionItem struct {
	ID              string    `json:"id"`
	MeetingID       string    `json:"meetingId"`
	Title           string    `json:"title"`
	Description     string    `json:"description"`
	AssigneeAgentID string    `json:"assigneeAgentId"`
	Priority        string    `json:"priority"`
	Status          string    `json:"status"`
	CreatedAt       time.Time `json:"createdAt"`
	UpdatedAt       time.Time `json:"updatedAt"`
}

// MeetingDetail 聚合会议及其参与人快照、工具快照、阶段、消息与待办。
type MeetingDetail struct {
	Meeting
	Participants []MeetingParticipant `json:"participants"`
	Tools        []MeetingTool        `json:"tools"`
	Phases       []MeetingPhase       `json:"phases"`
	Messages     []Message            `json:"messages"`
	ActionItems  []ActionItem         `json:"actionItems"`
}
