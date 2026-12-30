package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"agentplatform/internal/server/core"
	"agentplatform/internal/store"
)

func (s *server) handleListEnvironmentMeetings(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	envID := chi.URLParam(r, "id")

	if _, err := s.deps.Store.GetEnvironment(ctx, envID); err != nil {
		writeStoreError(w, err, "环境不存在或已删除")
		return
	}
	meetings, err := s.deps.Store.ListMeetingsByEnvironment(ctx, envID)
	if err != nil {
		writeInternalError(w)
		return
	}
	if meetings == nil {
		meetings = []store.Meeting{}
	}
	for i := range meetings {
		normalizeMeeting(&meetings[i])
	}
	writeJSON(w, http.StatusOK, meetingsResponse{Meetings: meetings})
}

func (s *server) handleCreateMeeting(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	envID := chi.URLParam(r, "id")

	if _, err := s.deps.Store.GetEnvironment(ctx, envID); err != nil {
		writeStoreError(w, err, "环境不存在或已删除")
		return
	}

	var req createMeetingRequest
	if err := decodeJSON(r, &req); err != nil {
		writeBadRequest(w, "请求体格式错误")
		return
	}

	topic := strings.TrimSpace(req.Topic)
	if topic == "" {
		writeBadRequest(w, "请填写会议议题")
		return
	}
	agenda := strings.TrimSpace(req.Agenda)

	// 协议：手动指定或自动路由。
	protocol := strings.TrimSpace(req.Protocol)
	protocolSource := store.ProtocolSourceAuto
	protocolReason := ""
	if protocol != "" {
		if _, ok := core.GetProtocol(protocol); !ok {
			writeBadRequest(w, "不支持的会议协议")
			return
		}
		protocolSource = store.ProtocolSourceManual
		protocolReason = "手动指定协议"
	} else {
		protocol, protocolReason = core.RouteProtocol(ctx, s.deps.LLM, topic, agenda)
	}

	// 角色模式。
	roleMode := strings.TrimSpace(req.RoleMode)
	if roleMode == "" {
		roleMode = store.RoleModeManual
	}
	if roleMode != store.RoleModeManual && roleMode != store.RoleModeAuto {
		writeBadRequest(w, "不支持的角色模式")
		return
	}

	// 每阶段轮数（默认 1，范围 1–3）。
	phaseRounds := 1
	if req.PhaseRounds != nil {
		phaseRounds = *req.PhaseRounds
	}
	if phaseRounds < 1 || phaseRounds > 3 {
		writeBadRequest(w, "每阶段轮数需为 1–3")
		return
	}

	hostAgentID := strings.TrimSpace(req.HostAgentID)
	autoRoleCount := 0
	var participants []store.MeetingParticipant
	var err error

	switch roleMode {
	case store.RoleModeAuto:
		if hostAgentID != "" {
			writeBadRequest(w, "自动生成角色模式下不能指定主持人，请改用手动模式或清空主持人")
			return
		}
		autoRoleCount = core.DefaultAutoRoleCount
		if req.AutoRoleCount != nil {
			autoRoleCount = *req.AutoRoleCount
		}
		if autoRoleCount < core.MinAutoRoleCount || autoRoleCount > core.MaxAutoRoleCount {
			writeBadRequest(w, "自动角色数量需为 2–8")
			return
		}
		roles := core.GenerateRoles(ctx, s.deps.LLM, protocol, topic, agenda, autoRoleCount)
		participants = make([]store.MeetingParticipant, 0, len(roles))
		for i, role := range roles {
			participants = append(participants, store.MeetingParticipant{
				AgentID:          "",
				Name:             role.Name,
				Role:             role.Role,
				Responsibilities: role.Responsibilities,
				SystemPrompt:     role.SystemPrompt,
				SpeakOrder:       i,
				RoleSource:       store.RoleSourceGenerated,
			})
		}
	default: // manual
		participants, err = s.buildManualParticipants(ctx, envID, req.ParticipantAgentIDs, hostAgentID)
		if err != nil {
			if apiErr, ok := err.(*requestError); ok {
				writeError(w, http.StatusBadRequest, ErrorCodeBadRequest, apiErr.message)
			} else {
				writeInternalError(w)
			}
			return
		}
	}

	var participantAgentSet map[string]bool
	if roleMode == store.RoleModeManual {
		participantAgentSet = make(map[string]bool, len(participants))
		for _, p := range participants {
			if id := strings.TrimSpace(p.AgentID); id != "" {
				participantAgentSet[id] = true
			}
		}
	}
	meetingTools, err := s.buildMeetingTools(ctx, req.ToolAgentIDs, participantAgentSet)
	if err != nil {
		if apiErr, ok := err.(*requestError); ok {
			writeError(w, http.StatusBadRequest, ErrorCodeBadRequest, apiErr.message)
		} else {
			writeInternalError(w)
		}
		return
	}

	proto, ok := core.GetProtocol(protocol)
	if !ok {
		writeBadRequest(w, "不支持的会议协议")
		return
	}
	phases := make([]store.MeetingPhase, 0, len(proto.Phases))
	for i, ph := range proto.Phases {
		phases = append(phases, store.MeetingPhase{
			PhaseKey:     ph.Key,
			PhaseName:    ph.Name,
			OrderIndex:   i,
			Goal:         ph.Goal,
			Instructions: ph.Instructions,
			Status:       store.PhaseStatusPending,
		})
	}

	meeting := &store.Meeting{
		EnvironmentID:    envID,
		Topic:            topic,
		Agenda:           agenda,
		Protocol:         protocol,
		ProtocolReason:   protocolReason,
		ProtocolSource:   protocolSource,
		RoleMode:         roleMode,
		AutoRoleCount:    autoRoleCount,
		PhaseRounds:      phaseRounds,
		HostAgentID:      hostAgentID,
		Status:           store.MeetingStatusDraft,
		CurrentPhaseKey:  "",
		Summary:          "",
		KeyPoints:        []string{},
		Decisions:        []string{},
		UnresolvedIssues: []store.UnresolvedIssue{},
		CompletionCheck:  []store.CompletionCheckItem{},
	}
	if err := s.deps.Store.CreateMeeting(ctx, meeting, participants, phases, meetingTools); err != nil {
		writeInternalError(w)
		return
	}

	detail, err := s.deps.Store.GetMeetingDetail(ctx, meeting.ID)
	if err != nil {
		writeInternalError(w)
		return
	}
	normalizeMeetingDetail(detail)
	writeJSON(w, http.StatusCreated, detail)
}

type requestError struct {
	message string
}

func (e *requestError) Error() string { return e.message }

// buildMeetingTools 按传入顺序去空、去重并校验工具 Agent，生成会议工具快照。
// participantAgentSet 非空时（manual 模式）禁止工具与参与人重叠；auto 模式传 nil。
func (s *server) buildMeetingTools(ctx context.Context, toolAgentIDs []string, participantAgentSet map[string]bool) ([]store.MeetingTool, error) {
	cleaned := make([]string, 0, len(toolAgentIDs))
	seen := make(map[string]bool, len(toolAgentIDs))
	for _, raw := range toolAgentIDs {
		id := strings.TrimSpace(raw)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		cleaned = append(cleaned, id)
	}
	tools := make([]store.MeetingTool, 0, len(cleaned))
	now := time.Now().UTC()
	for i, id := range cleaned {
		agent, err := s.deps.Store.GetAgent(ctx, id)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, &requestError{message: fmt.Sprintf("工具 Agent 不存在: %s", id)}
			}
			return nil, err
		}
		toolType := strings.TrimSpace(agent.ToolType)
		if toolType == "" {
			toolType = "llm"
		}
		if s.deps.Tools != nil {
			if _, ok := s.deps.Tools.Get(toolType); !ok {
				return nil, &requestError{message: fmt.Sprintf("工具 Agent %q 的工具类型 %q 未注册", agent.Name, toolType)}
			}
		}
		if participantAgentSet != nil && participantAgentSet[id] {
			return nil, &requestError{message: fmt.Sprintf("工具 Agent %q 不能同时作为会议参与人", agent.Name)}
		}
		tools = append(tools, store.MeetingTool{
			AgentID:          agent.ID,
			Name:             agent.Name,
			Role:             agent.Role,
			Responsibilities: agent.Responsibilities,
			SystemPrompt:     agent.SystemPrompt,
			ToolType:         toolType,
			ToolConfig:       agent.ToolConfig,
			Model:            agent.Model,
			Temperature:      agent.Temperature,
			OrderIndex:       i,
			CreatedAt:        now,
		})
	}
	return tools, nil
}

func (s *server) buildManualParticipants(ctx context.Context, envID string, participantIDs []string, hostAgentID string) ([]store.MeetingParticipant, error) {
	members, err := s.deps.Store.ListEnvironmentMembers(ctx, envID)
	if err != nil {
		return nil, err
	}
	memberByAgent := make(map[string]store.EnvironmentMember, len(members))
	for _, m := range members {
		memberByAgent[m.AgentID] = m
	}

	selectedIDs := make([]string, 0, len(members))
	if len(participantIDs) == 0 {
		for _, m := range members {
			selectedIDs = append(selectedIDs, m.AgentID)
		}
	} else {
		for _, raw := range participantIDs {
			id := strings.TrimSpace(raw)
			if id == "" {
				return nil, &requestError{message: "参与人 ID 不能为空"}
			}
			selectedIDs = append(selectedIDs, id)
		}
	}
	if len(selectedIDs) == 0 {
		return nil, &requestError{message: "请至少选择 1 名参与人"}
	}

	seen := make(map[string]struct{}, len(selectedIDs))
	for _, id := range selectedIDs {
		if _, dup := seen[id]; dup {
			return nil, &requestError{message: "参与人不能重复"}
		}
		seen[id] = struct{}{}
		member, ok := memberByAgent[id]
		if !ok || member.Agent == nil {
			return nil, &requestError{message: "参与人必须是该环境的成员"}
		}
	}
	if hostAgentID != "" {
		if _, ok := seen[hostAgentID]; !ok {
			return nil, &requestError{message: "主持人必须是本次会议参与人"}
		}
	}

	participants := make([]store.MeetingParticipant, 0, len(selectedIDs))
	for i, id := range selectedIDs {
		member := memberByAgent[id]
		agent := member.Agent
		role := strings.TrimSpace(member.RoleInEnv)
		if role == "" {
			role = agent.Role
		}
		participants = append(participants, store.MeetingParticipant{
			AgentID:          agent.ID,
			Name:             agent.Name,
			Role:             role,
			Responsibilities: agent.Responsibilities,
			SystemPrompt:     agent.SystemPrompt,
			SpeakOrder:       i,
			RoleSource:       store.RoleSourceAgent,
		})
	}
	return participants, nil
}

func (s *server) handleGetMeeting(w http.ResponseWriter, r *http.Request) {
	detail, err := s.deps.Store.GetMeetingDetail(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeStoreError(w, err, "会议不存在或已删除")
		return
	}
	normalizeMeetingDetail(detail)
	writeJSON(w, http.StatusOK, detail)
}

func (s *server) handleDeleteMeeting(w http.ResponseWriter, r *http.Request) {
	if err := s.deps.Store.DeleteMeeting(r.Context(), chi.URLParam(r, "id")); err != nil {
		writeStoreError(w, err, "会议不存在或已删除")
		return
	}
	writeNoContent(w)
}

func (s *server) handleExportMeeting(w http.ResponseWriter, r *http.Request) {
	detail, err := s.deps.Store.GetMeetingDetail(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeStoreError(w, err, "会议不存在或已删除")
		return
	}
	normalizeMeetingDetail(detail)

	phaseArtifacts := make([]exportPhaseArtifact, 0, len(detail.Phases))
	for _, ph := range detail.Phases {
		phaseArtifacts = append(phaseArtifacts, exportPhaseArtifact{
			PhaseKey:   ph.PhaseKey,
			PhaseName:  ph.PhaseName,
			OrderIndex: ph.OrderIndex,
			Status:     ph.Status,
			Artifact:   ph.Artifact,
		})
	}

	resp := exportResponse{
		Task: exportTask{
			Topic:  detail.Topic,
			Agenda: detail.Agenda,
		},
		Protocol:             detail.Protocol,
		RoutingJustification: detail.ProtocolReason,
		Roles:                detail.Participants,
		Tools:                detail.Tools,
		PhaseArtifacts:       phaseArtifacts,
		UnresolvedIssues:     detail.UnresolvedIssues,
		CompletionCheck:      detail.CompletionCheck,
		FinalAnswer: exportFinalAnswer{
			Summary:     detail.Summary,
			KeyPoints:   detail.KeyPoints,
			Decisions:   detail.Decisions,
			ActionItems: detail.ActionItems,
		},
		Transcript: detail.Messages,
	}
	writeJSON(w, http.StatusOK, resp)
}

// checkMeetingAndEngine 校验会议存在并检查 Engine 是否已接入。
func (s *server) checkMeetingAndEngine(w http.ResponseWriter, r *http.Request) (string, bool) {
	meetingID := chi.URLParam(r, "id")
	if _, err := s.deps.Store.GetMeeting(r.Context(), meetingID); err != nil {
		writeStoreError(w, err, "会议不存在或已删除")
		return "", false
	}
	if s.deps.Engine == nil {
		writeError(w, http.StatusNotImplemented, ErrorCodeNotImplemented, "会议编排引擎尚未就绪")
		return "", false
	}
	return meetingID, true
}

func (s *server) handleStartMeeting(w http.ResponseWriter, r *http.Request) {
	meetingID, ok := s.checkMeetingAndEngine(w, r)
	if !ok {
		return
	}
	if err := s.deps.Engine.Start(r.Context(), meetingID); err != nil {
		writeEngineError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *server) handleStopMeeting(w http.ResponseWriter, r *http.Request) {
	meetingID, ok := s.checkMeetingAndEngine(w, r)
	if !ok {
		return
	}
	if err := s.deps.Engine.Stop(r.Context(), meetingID); err != nil {
		writeEngineError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *server) handleConfirmMeeting(w http.ResponseWriter, r *http.Request) {
	meetingID, ok := s.checkMeetingAndEngine(w, r)
	if !ok {
		return
	}
	var payload core.ConfirmPayload
	if err := decodeOptionalJSON(r, &payload); err != nil {
		writeBadRequest(w, "请求体格式错误")
		return
	}
	if err := s.deps.Engine.Confirm(r.Context(), meetingID, payload); err != nil {
		writeEngineError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *server) handleRetrySummary(w http.ResponseWriter, r *http.Request) {
	meetingID, ok := s.checkMeetingAndEngine(w, r)
	if !ok {
		return
	}
	if err := s.deps.Engine.RetrySummary(r.Context(), meetingID); err != nil {
		writeEngineError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
