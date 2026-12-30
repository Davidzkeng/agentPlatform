package core

import (
	"context"

	"agentplatform/internal/store"
)

// Engine 是会议编排引擎接口（P4 实现）。
type Engine interface {
	Start(ctx context.Context, meetingID string) error
	Stop(ctx context.Context, meetingID string) error
	Confirm(ctx context.Context, meetingID string, payload ConfirmPayload) error
	RetrySummary(ctx context.Context, meetingID string) error
}

// ConfirmActionItem 是确认开工时提交的一条待办编辑项。
type ConfirmActionItem struct {
	ID              string `json:"id"`
	Title           string `json:"title"`
	Description     string `json:"description"`
	AssigneeAgentID string `json:"assigneeAgentId"`
	Priority        string `json:"priority"`
}

// ConfirmPayload 是人工确认开工时可编辑的会议总结与待办内容。
type ConfirmPayload struct {
	Summary          *string                  `json:"summary,omitempty"`
	KeyPoints        *[]string                `json:"keyPoints,omitempty"`
	Decisions        *[]string                `json:"decisions,omitempty"`
	UnresolvedIssues *[]store.UnresolvedIssue `json:"unresolvedIssues,omitempty"`
	ActionItems      *[]ConfirmActionItem     `json:"actionItems,omitempty"`
}
