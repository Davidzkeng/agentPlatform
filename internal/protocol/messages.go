// Package protocol 定义 WebSocket 实时通道的消息与事件契约（JSON camelCase）。
// 与 web/src/lib/protocol.ts 保持字段一致。
package protocol

import "agentplatform/internal/store"

// 客户端 → 服务端消息类型。
const (
	TypeSubscribe   = "subscribe"
	TypeUnsubscribe = "unsubscribe"
)

// 服务端 → 客户端事件类型。
const (
	TypeMeetingStatus      = "meeting.status"
	TypeMeetingPhase       = "meeting.phase"
	TypePhaseArtifact      = "phase.artifact"
	TypeMessageDelta       = "message.delta"
	TypeMessageCreated     = "message.created"
	TypeToolStatus         = "tool.status"
	TypeMeetingSummary     = "meeting.summary"
	TypeActionItemsUpdated = "action_items.updated"
	TypeError              = "error"
)

// ClientMessage 是客户端发送的订阅/取消订阅消息。
type ClientMessage struct {
	Type      string `json:"type"`
	MeetingID string `json:"meetingId"`
}

// MeetingStatusEvent 表示会议状态变化。
type MeetingStatusEvent struct {
	Type            string `json:"type"`
	MeetingID       string `json:"meetingId"`
	Status          string `json:"status"`
	CurrentPhaseKey string `json:"currentPhaseKey,omitempty"`
}

// MeetingPhaseEvent 表示阶段状态变化。
type MeetingPhaseEvent struct {
	Type       string `json:"type"`
	MeetingID  string `json:"meetingId"`
	PhaseKey   string `json:"phaseKey"`
	PhaseIndex int    `json:"phaseIndex"`
	PhaseName  string `json:"phaseName"`
	Status     string `json:"status"`
}

// PhaseArtifactEvent 表示阶段产物生成。
type PhaseArtifactEvent struct {
	Type      string              `json:"type"`
	MeetingID string              `json:"meetingId"`
	PhaseKey  string              `json:"phaseKey"`
	Artifact  store.PhaseArtifact `json:"artifact"`
}

// MessageDeltaEvent 表示流式发言的增量内容。
type MessageDeltaEvent struct {
	Type       string `json:"type"`
	MeetingID  string `json:"meetingId"`
	MessageID  string `json:"messageId"`
	AgentID    string `json:"agentId"`
	PhaseKey   string `json:"phaseKey"`
	PhaseIndex int    `json:"phaseIndex"`
	Round      int    `json:"round"`
	Delta      string `json:"delta"`
}

// MessageCreatedEvent 表示一条完整发言已落库。
type MessageCreatedEvent struct {
	Type      string        `json:"type"`
	MeetingID string        `json:"meetingId"`
	Message   store.Message `json:"message"`
}

// ToolStatusEvent 表示会议中一次工具调用的状态（running|done|failed）。
type ToolStatusEvent struct {
	Type       string `json:"type"`
	MeetingID  string `json:"meetingId"`
	PhaseKey   string `json:"phaseKey"`
	AgentID    string `json:"agentId"`
	Name       string `json:"name"`
	ToolType   string `json:"toolType"`
	Capability string `json:"capability"`
	Status     string `json:"status"`
	Error      string `json:"error,omitempty"`
}

// MeetingSummaryEvent 表示最终总结与待办生成完成。
type MeetingSummaryEvent struct {
	Type             string                      `json:"type"`
	MeetingID        string                      `json:"meetingId"`
	Summary          string                      `json:"summary"`
	KeyPoints        []string                    `json:"keyPoints"`
	Decisions        []string                    `json:"decisions"`
	UnresolvedIssues []store.UnresolvedIssue     `json:"unresolvedIssues"`
	CompletionCheck  []store.CompletionCheckItem `json:"completionCheck"`
	ActionItems      []store.ActionItem          `json:"actionItems"`
}

// ActionItemsUpdatedEvent 表示待办列表变更（确认开工等）。
type ActionItemsUpdatedEvent struct {
	Type        string             `json:"type"`
	MeetingID   string             `json:"meetingId"`
	ActionItems []store.ActionItem `json:"actionItems"`
}

// ErrorEvent 表示服务端错误通知。
type ErrorEvent struct {
	Type      string `json:"type"`
	MeetingID string `json:"meetingId"`
	Message   string `json:"message"`
}
