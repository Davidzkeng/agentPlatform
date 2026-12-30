package api

import (
	"encoding/json"

	"agentplatform/internal/store"
)

// errorEnvelope 是统一 JSON 错误结构。
type errorEnvelope struct {
	Error errorBody `json:"error"`
}

type errorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// 请求 DTO。

type agentRequest struct {
	Name             string          `json:"name"`
	Role             string          `json:"role"`
	Responsibilities string          `json:"responsibilities"`
	SystemPrompt     string          `json:"systemPrompt"`
	Model            string          `json:"model"`
	Temperature      float64         `json:"temperature"`
	ToolType         string          `json:"toolType"`
	ToolConfig       json.RawMessage `json:"toolConfig"`
}

type environmentRequest struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

type addMemberRequest struct {
	AgentID   string `json:"agentId"`
	RoleInEnv string `json:"roleInEnv"`
}

type createMeetingRequest struct {
	Topic               string   `json:"topic"`
	Agenda              string   `json:"agenda"`
	Protocol            string   `json:"protocol"`
	RoleMode            string   `json:"roleMode"`
	AutoRoleCount       *int     `json:"autoRoleCount"`
	ParticipantAgentIDs []string `json:"participantAgentIds"`
	HostAgentID         string   `json:"hostAgentId"`
	PhaseRounds         *int     `json:"phaseRounds"`
	ToolAgentIDs        []string `json:"toolAgentIds"`
}

// 响应 DTO。

type agentsResponse struct {
	Agents []store.Agent `json:"agents"`
}

type environmentsResponse struct {
	Environments []store.Environment `json:"environments"`
}

type environmentDetailResponse struct {
	Environment store.Environment         `json:"environment"`
	Members     []store.EnvironmentMember `json:"members"`
	Meetings    []store.Meeting           `json:"meetings"`
}

type meetingsResponse struct {
	Meetings []store.Meeting `json:"meetings"`
}

type actionItemsResponse struct {
	ActionItems []store.ActionItem `json:"actionItems"`
}

// 导出（AgendaFlow 风格 JSON）DTO。

type exportTask struct {
	Topic  string `json:"topic"`
	Agenda string `json:"agenda"`
}

type exportPhaseArtifact struct {
	PhaseKey   string               `json:"phaseKey"`
	PhaseName  string               `json:"phaseName"`
	OrderIndex int                  `json:"orderIndex"`
	Status     string               `json:"status"`
	Artifact   *store.PhaseArtifact `json:"artifact"`
}

type exportFinalAnswer struct {
	Summary     string             `json:"summary"`
	KeyPoints   []string           `json:"keyPoints"`
	Decisions   []string           `json:"decisions"`
	ActionItems []store.ActionItem `json:"actionItems"`
}

type exportResponse struct {
	Task                 exportTask                  `json:"task"`
	Protocol             string                      `json:"protocol"`
	RoutingJustification string                      `json:"routingJustification"`
	Roles                []store.MeetingParticipant  `json:"roles"`
	Tools                []store.MeetingTool         `json:"tools"`
	PhaseArtifacts       []exportPhaseArtifact       `json:"phaseArtifacts"`
	UnresolvedIssues     []store.UnresolvedIssue     `json:"unresolvedIssues"`
	CompletionCheck      []store.CompletionCheckItem `json:"completionCheck"`
	FinalAnswer          exportFinalAnswer           `json:"finalAnswer"`
	Transcript           []store.Message             `json:"transcript"`
}

// normalizeMeeting 确保会议 JSON 数组字段不为 null。
func normalizeMeeting(m *store.Meeting) {
	if m.KeyPoints == nil {
		m.KeyPoints = []string{}
	}
	if m.Decisions == nil {
		m.Decisions = []string{}
	}
	if m.UnresolvedIssues == nil {
		m.UnresolvedIssues = []store.UnresolvedIssue{}
	}
	if m.CompletionCheck == nil {
		m.CompletionCheck = []store.CompletionCheckItem{}
	}
}

// normalizeMeetingDetail 确保会议详情各数组字段不为 null。
func normalizeMeetingDetail(d *store.MeetingDetail) {
	normalizeMeeting(&d.Meeting)
	if d.Participants == nil {
		d.Participants = []store.MeetingParticipant{}
	}
	if d.Tools == nil {
		d.Tools = []store.MeetingTool{}
	}
	if d.Phases == nil {
		d.Phases = []store.MeetingPhase{}
	}
	if d.Messages == nil {
		d.Messages = []store.Message{}
	}
	if d.ActionItems == nil {
		d.ActionItems = []store.ActionItem{}
	}
}
