package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"agentplatform/internal/llm"
	"agentplatform/internal/protocol"
	"agentplatform/internal/server/ws"
	"agentplatform/internal/store"
	"agentplatform/internal/tools"
)

const (
	maxToolRounds        = 2
	maxToolCallsPerRound = 3
	maxToolResultBytes   = 8 * 1024
	toolResultSuffix     = "\n...[结果已截断]"
)

// MeetingEngine 是会议编排引擎（Moderator + 四阶段状态机）的实现。
type MeetingEngine struct {
	store              *store.Store
	client             llm.Client
	hub                *ws.Hub
	maxContextMessages int
	sink               TaskSink
	registry           *tools.Registry

	mu      sync.Mutex
	running map[string]*runningMeeting
}

type runningMeeting struct {
	cancel  context.CancelFunc
	stopped atomic.Bool
}

var _ Engine = (*MeetingEngine)(nil)

// NewMeetingEngine 构造会议编排引擎。
// maxContextMessages <= 0 时默认 40；sink 为 nil 时使用 StoreTaskSink；hub 可为 nil（广播 no-op）；
// registry 可为 nil（不启用会议工具调用）。
func NewMeetingEngine(st *store.Store, client llm.Client, hub *ws.Hub, maxContextMessages int, sink TaskSink, registry *tools.Registry) *MeetingEngine {
	if maxContextMessages <= 0 {
		maxContextMessages = defaultMaxContextMessages
	}
	if sink == nil {
		sink = StoreTaskSink{}
	}
	return &MeetingEngine{
		store:              st,
		client:             client,
		hub:                hub,
		maxContextMessages: maxContextMessages,
		sink:               sink,
		registry:           registry,
		running:            make(map[string]*runningMeeting),
	}
}

func (e *MeetingEngine) now() time.Time {
	return time.Now().UTC()
}

func (e *MeetingEngine) dbCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 30*time.Second)
}

func (e *MeetingEngine) finishRun(meetingID string, rm *runningMeeting) {
	if rm != nil && rm.cancel != nil {
		rm.cancel()
	}
	e.mu.Lock()
	if cur, ok := e.running[meetingID]; ok && cur == rm {
		delete(e.running, meetingID)
	}
	e.mu.Unlock()
}

func (e *MeetingEngine) broadcast(meetingID string, event any) {
	if e == nil || e.hub == nil || event == nil {
		return
	}
	e.hub.Broadcast(meetingID, event)
}

func (e *MeetingEngine) broadcastStatus(meetingID, status, currentPhaseKey string) {
	e.broadcast(meetingID, protocol.MeetingStatusEvent{
		Type:            protocol.TypeMeetingStatus,
		MeetingID:       meetingID,
		Status:          status,
		CurrentPhaseKey: currentPhaseKey,
	})
}

func (e *MeetingEngine) broadcastPhase(meetingID string, phase store.MeetingPhase, status string) {
	e.broadcast(meetingID, protocol.MeetingPhaseEvent{
		Type:       protocol.TypeMeetingPhase,
		MeetingID:  meetingID,
		PhaseKey:   phase.PhaseKey,
		PhaseIndex: phase.OrderIndex,
		PhaseName:  phase.PhaseName,
		Status:     status,
	})
}

// Start 校验会议并异步启动四阶段讨论，立即返回 nil。
func (e *MeetingEngine) Start(ctx context.Context, meetingID string) error {
	meeting, err := e.store.GetMeeting(ctx, meetingID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("会议不存在或已删除")
		}
		return fmt.Errorf("读取会议失败: %w", err)
	}
	if meeting.Status != store.MeetingStatusDraft {
		return fmt.Errorf("当前会议状态不允许开始")
	}
	if strings.TrimSpace(meeting.Topic) == "" {
		return fmt.Errorf("会议议题不能为空，参数无效")
	}
	participants, err := e.store.ListMeetingParticipants(ctx, meetingID)
	if err != nil {
		return fmt.Errorf("读取会议参与人失败: %w", err)
	}
	if len(participants) == 0 {
		return fmt.Errorf("会议没有参与人，无法开始")
	}
	phases, err := e.store.ListMeetingPhases(ctx, meetingID)
	if err != nil {
		return fmt.Errorf("读取会议阶段失败: %w", err)
	}
	if len(phases) != 4 {
		return fmt.Errorf("会议阶段定义不完整，必须为 4 个阶段")
	}
	meetingTools, err := e.store.ListMeetingTools(ctx, meetingID)
	if err != nil {
		return fmt.Errorf("读取会议工具失败: %w", err)
	}

	e.mu.Lock()
	if _, exists := e.running[meetingID]; exists {
		e.mu.Unlock()
		return fmt.Errorf("会议正在运行中，请勿重复开始")
	}
	runCtx, cancel := context.WithCancel(context.Background())
	rm := &runningMeeting{cancel: cancel}
	e.running[meetingID] = rm
	e.mu.Unlock()

	now := e.now()
	meeting.Status = store.MeetingStatusRunning
	meeting.StartedAt = &now
	meeting.CurrentPhaseKey = ""
	if err := e.store.UpdateMeeting(ctx, meeting); err != nil {
		e.finishRun(meetingID, rm)
		return fmt.Errorf("更新会议状态失败: %w", err)
	}
	e.broadcastStatus(meetingID, store.MeetingStatusRunning, "")

	go e.runMeeting(runCtx, meetingID, rm, *meeting, participants, phases, meetingTools)
	return nil
}

// Stop 停止 RUNNING 中的会议：置停止标志并取消当前 LLM 调用，立即返回，由后台异步收尾并进入总结。
func (e *MeetingEngine) Stop(ctx context.Context, meetingID string) error {
	meeting, err := e.store.GetMeeting(ctx, meetingID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("会议不存在或已删除")
		}
		return fmt.Errorf("读取会议失败: %w", err)
	}
	if meeting.Status != store.MeetingStatusRunning {
		return fmt.Errorf("当前会议不在进行中，无法结束并总结")
	}

	e.mu.Lock()
	rm, ok := e.running[meetingID]
	if !ok {
		e.mu.Unlock()
		return fmt.Errorf("会议当前状态异常，未找到运行中的任务，无法停止")
	}
	rm.stopped.Store(true)
	rm.cancel()
	e.mu.Unlock()
	return nil
}

// RetrySummary 对 FAILED 会议重新执行总结流程。
func (e *MeetingEngine) RetrySummary(ctx context.Context, meetingID string) error {
	meeting, err := e.store.GetMeeting(ctx, meetingID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("会议不存在或已删除")
		}
		return fmt.Errorf("读取会议失败: %w", err)
	}
	if meeting.Status != store.MeetingStatusFailed {
		return fmt.Errorf("当前会议状态不允许重试总结")
	}

	e.mu.Lock()
	if _, exists := e.running[meetingID]; exists {
		e.mu.Unlock()
		return fmt.Errorf("会议总结任务正在运行，请勿重复操作")
	}
	_, cancel := context.WithCancel(context.Background())
	rm := &runningMeeting{cancel: cancel}
	e.running[meetingID] = rm
	e.mu.Unlock()

	meeting.Status = store.MeetingStatusSummarizing
	if err := e.store.UpdateMeeting(ctx, meeting); err != nil {
		e.finishRun(meetingID, rm)
		return fmt.Errorf("更新会议状态失败: %w", err)
	}
	e.broadcastStatus(meetingID, store.MeetingStatusSummarizing, meeting.CurrentPhaseKey)

	go func() {
		defer e.finishRun(meetingID, rm)
		if err := e.runSummary(meetingID, rm); err != nil {
			log.Printf("[engine] meeting %s retry summary failed: %v", meetingID, err)
		}
	}()
	return nil
}

// runMeeting 在独立 goroutine 中执行四阶段讨论，结束后进入总结流程。
func (e *MeetingEngine) runMeeting(runCtx context.Context, meetingID string, rm *runningMeeting, meeting store.Meeting, participants []store.MeetingParticipant, phases []store.MeetingPhase, meetingTools []store.MeetingTool) {
	defer e.finishRun(meetingID, rm)

	if meeting.PhaseRounds <= 0 {
		meeting.PhaseRounds = 1
	}
	messages := make([]store.Message, 0, len(phases)*meeting.PhaseRounds*len(participants))
	stopped := false

	for i := range phases {
		phase := &phases[i]
		if rm.stopped.Load() || runCtx.Err() != nil {
			stopped = true
			e.skipPhases(meetingID, phases, i)
			break
		}

		now := e.now()
		phase.Status = store.PhaseStatusRunning
		phase.StartedAt = &now
		dbc, cancel := e.dbCtx()
		if err := e.store.UpdateMeetingPhase(dbc, phase); err != nil {
			log.Printf("[engine] meeting %s phase %s mark running failed: %v", meetingID, phase.PhaseKey, err)
		}
		meeting.CurrentPhaseKey = phase.PhaseKey
		if err := e.store.UpdateMeeting(dbc, &meeting); err != nil {
			log.Printf("[engine] meeting %s update current phase failed: %v", meetingID, err)
		}
		cancel()
		e.broadcastPhase(meetingID, *phase, store.PhaseStatusRunning)
		e.broadcastStatus(meetingID, store.MeetingStatusRunning, phase.PhaseKey)

		phaseMessages := make([]store.Message, 0)
		phaseHasContent := false
		state := &speakRunState{
			allMessages:   &messages,
			phaseMessages: &phaseMessages,
			hasContent:    &phaseHasContent,
		}
		order := speakingOrder(participants, meeting.HostAgentID)

		for round := 1; round <= meeting.PhaseRounds && !stopped; round++ {
			for pi := range order {
				if rm.stopped.Load() || runCtx.Err() != nil {
					stopped = true
					break
				}
				participant := order[pi]
				prior := phases[:i]
				content, msgID, err := e.speak(runCtx, meeting, *phase, round, participant, prior, meeting.UnresolvedIssues, meetingTools, state)
				if err != nil {
					if rm.stopped.Load() || runCtx.Err() != nil {
						stopped = true
						break
					}
					sysMsg := buildSystemMessage(meetingID, *phase, round, fmt.Sprintf("[发言失败: %s: %v]", participant.Name, err))
					e.addAndBroadcastMessage(meetingID, &sysMsg)
					messages = append(messages, sysMsg)
					phaseMessages = append(phaseMessages, sysMsg)
					continue
				}
				msg := store.Message{
					ID:            msgID,
					MeetingID:     meetingID,
					PhaseKey:      phase.PhaseKey,
					PhaseIndex:    phase.OrderIndex,
					Round:         round,
					SenderType:    store.SenderTypeAgent,
					SenderAgentID: participant.AgentID,
					SenderName:    participant.Name,
					Role:          participant.Role,
					Content:       content,
				}
				e.addAndBroadcastMessage(meetingID, &msg)
				messages = append(messages, msg)
				phaseMessages = append(phaseMessages, msg)
				phaseHasContent = true
			}
		}

		prior := phases[:i]
		if stopped || rm.stopped.Load() || runCtx.Err() != nil {
			stopped = true
			e.finalizePhaseOnStop(meetingID, &meeting, phase, phaseMessages, prior, phaseHasContent)
			e.skipPhases(meetingID, phases, i+1)
			break
		}

		artifact, err := e.synthesizeArtifact(runCtx, meeting, *phase, phaseMessages, prior, meeting.UnresolvedIssues)
		if err != nil {
			if rm.stopped.Load() || runCtx.Err() != nil {
				stopped = true
				e.finalizePhaseOnStop(meetingID, &meeting, phase, phaseMessages, prior, phaseHasContent)
				e.skipPhases(meetingID, phases, i+1)
				break
			}
			artifact = store.PhaseArtifact{
				Summary:          "",
				KeyFindings:      []string{},
				Decisions:        []string{},
				UnresolvedIssues: []string{},
				Error:            err.Error(),
			}
		}
		e.completePhase(meetingID, &meeting, phase, artifact)

		if rm.stopped.Load() || runCtx.Err() != nil {
			stopped = true
			e.skipPhases(meetingID, phases, i+1)
			break
		}
	}
	_ = stopped

	if err := e.runSummary(meetingID, rm); err != nil {
		log.Printf("[engine] meeting %s summary failed: %v", meetingID, err)
	}
}

// speakRunState 是单次发言过程中与阶段循环共享的可变状态（工具消息需同步追加）。
type speakRunState struct {
	allMessages   *[]store.Message
	phaseMessages *[]store.Message
	hasContent    *bool
}

// toolBinding 描述一个 LLM 可调用工具函数与工具实例/能力的映射。
type toolBinding struct {
	functionName string
	tool         tools.Tool
	capability   tools.Capability
	spec         tools.AgentSpec
}

// speak 调用 LLM 流式生成单条发言（失败重试 1 次）。
// 当会议配置了工具、registry 非空且 LLM 客户端实现 ToolCallingClient 时，进入工具调用循环；
// 否则保持原有 ChatStream 路径不变。
func (e *MeetingEngine) speak(ctx context.Context, meeting store.Meeting, phase store.MeetingPhase, round int, participant store.MeetingParticipant, prior []store.MeetingPhase, issues []store.UnresolvedIssue, meetingTools []store.MeetingTool, state *speakRunState) (string, string, error) {
	if e.client == nil {
		return "", "", errors.New("LLM 客户端未配置")
	}
	if state == nil {
		empty := make([]store.Message, 0)
		hasContent := false
		state = &speakRunState{allMessages: &empty, phaseMessages: &empty, hasContent: &hasContent}
	}
	req := BuildSpeechPrompt(meeting, phase, round, participant, prior, issues, *state.allMessages, e.maxContextMessages)

	var (
		toolClient llm.ToolCallingClient
		bindings   map[string]toolBinding
	)
	if len(meetingTools) > 0 && e.registry != nil {
		if tc, ok := e.client.(llm.ToolCallingClient); ok {
			toolSpecs, builtBindings, descriptors := e.buildToolBindings(meetingTools)
			if len(toolSpecs) > 0 {
				toolClient = tc
				bindings = builtBindings
				req.Tools = toolSpecs
				if len(req.Messages) > 0 && req.Messages[0].Role == "system" {
					if guidance := BuildToolGuidance(descriptors); guidance != "" {
						req.Messages[0].Content = strings.TrimRight(req.Messages[0].Content, "\n") + "\n\n" + guidance
					}
				}
			}
		}
	}

	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		if err := ctx.Err(); err != nil {
			return "", "", err
		}
		msgID := uuid.NewString()
		onDelta := func(delta string) error {
			if delta == "" {
				return nil
			}
			e.broadcast(meeting.ID, protocol.MessageDeltaEvent{
				Type:       protocol.TypeMessageDelta,
				MeetingID:  meeting.ID,
				MessageID:  msgID,
				AgentID:    participant.AgentID,
				PhaseKey:   phase.PhaseKey,
				PhaseIndex: phase.OrderIndex,
				Round:      round,
				Delta:      delta,
			})
			return nil
		}
		var (
			text    string
			callErr error
		)
		if toolClient != nil {
			text, callErr = e.chatWithToolLoop(ctx, meeting, phase, round, prior, issues, state, req, toolClient, bindings, onDelta)
		} else {
			text, callErr = e.client.ChatStream(ctx, req, onDelta)
		}
		if callErr != nil {
			lastErr = callErr
			if ctx.Err() != nil {
				return "", "", ctx.Err()
			}
			continue
		}
		text = strings.TrimSpace(text)
		if text == "" {
			lastErr = errors.New("LLM 返回空内容")
			continue
		}
		return text, msgID, nil
	}
	if lastErr == nil {
		lastErr = errors.New("发言失败")
	}
	return "", "", lastErr
}

// buildToolBindings 为每个会议工具构建实例并按能力生成 LLM function tool 规格与映射。
func (e *MeetingEngine) buildToolBindings(meetingTools []store.MeetingTool) ([]llm.ToolSpec, map[string]toolBinding, []ToolDescriptor) {
	specs := make([]llm.ToolSpec, 0)
	bindings := make(map[string]toolBinding)
	descriptors := make([]ToolDescriptor, 0)
	usedNames := make(map[string]bool)

	for index, mt := range meetingTools {
		spec := tools.AgentSpec{
			AgentID:          mt.AgentID,
			Name:             mt.Name,
			Role:             mt.Role,
			Responsibilities: mt.Responsibilities,
			SystemPrompt:     mt.SystemPrompt,
			ToolType:         mt.ToolType,
			ToolConfig:       mt.ToolConfig,
			Model:            mt.Model,
			Temperature:      mt.Temperature,
		}
		tool, err := e.registry.Build(spec)
		if err != nil {
			log.Printf("[engine] build meeting tool %q (type=%q) failed: %v", mt.Name, mt.ToolType, err)
			continue
		}
		for _, capability := range tool.Capabilities() {
			capName := strings.TrimSpace(capability.Name)
			if capName == "" {
				continue
			}
			fnName := uniqueToolName(fmt.Sprintf("tool_%d_%s", index, capName), usedNames)
			desc := fmt.Sprintf("工具：%s（%s）。%s",
				strings.TrimSpace(mt.Name), strings.TrimSpace(mt.Role), strings.TrimSpace(capability.Description))
			params := capability.InputSchema
			if params == nil {
				params = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			specs = append(specs, llm.ToolSpec{
				Name:        fnName,
				Description: desc,
				Parameters:  params,
			})
			bindings[fnName] = toolBinding{
				functionName: fnName,
				tool:         tool,
				capability:   capability,
				spec:         spec,
			}
			descriptors = append(descriptors, ToolDescriptor{Name: fnName, Description: desc})
		}
	}
	return specs, bindings, descriptors
}

func uniqueToolName(raw string, used map[string]bool) string {
	base := sanitizeToolName(raw)
	name := base
	for i := 2; used[name]; i++ {
		suffix := fmt.Sprintf("_%d", i)
		trimmed := base
		if len(trimmed)+len(suffix) > 64 {
			trimmed = trimmed[:64-len(suffix)]
		}
		name = trimmed + suffix
	}
	used[name] = true
	return name
}

func sanitizeToolName(raw string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(raw) {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteRune('_')
		}
	}
	out := b.String()
	if out == "" {
		out = "tool"
	}
	if len(out) > 64 {
		out = out[:64]
	}
	return out
}

// chatWithToolLoop 执行最多 maxToolRounds 轮工具调用循环，返回最终发言内容。
func (e *MeetingEngine) chatWithToolLoop(ctx context.Context, meeting store.Meeting, phase store.MeetingPhase, round int, prior []store.MeetingPhase, issues []store.UnresolvedIssue, state *speakRunState, baseReq llm.ChatRequest, toolClient llm.ToolCallingClient, bindings map[string]toolBinding, onDelta func(delta string) error) (string, error) {
	conv := make([]llm.Message, 0, len(baseReq.Messages)+maxToolCallsPerRound*maxToolRounds+maxToolRounds)
	conv = append(conv, baseReq.Messages...)

	for toolRound := 0; toolRound <= maxToolRounds; toolRound++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		req := baseReq
		req.Messages = conv
		turn, err := toolClient.ChatWithTools(ctx, req, onDelta)
		if err != nil {
			return "", err
		}
		if len(turn.ToolCalls) == 0 {
			return turn.Content, nil
		}
		if toolRound == maxToolRounds {
			// 超过工具调用轮数上限：不再执行更多工具，返回空内容进入 speak 重试/失败逻辑。
			return "", nil
		}
		conv = append(conv, llm.Message{
			Role:      "assistant",
			Content:   turn.Content,
			ToolCalls: turn.ToolCalls,
		})
		for i, call := range turn.ToolCalls {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			if i >= maxToolCallsPerRound {
				conv = append(conv, llm.Message{
					Role:       "tool",
					ToolCallID: call.ID,
					Content:    fmt.Sprintf("工具调用失败: 超过每轮最多 %d 个工具调用上限", maxToolCallsPerRound),
				})
				continue
			}
			binding, ok := bindings[call.Name]
			if !ok {
				conv = append(conv, llm.Message{
					Role:       "tool",
					ToolCallID: call.ID,
					Content:    fmt.Sprintf("工具调用失败: 未知工具 %q", call.Name),
				})
				continue
			}
			resultContent, callErr := e.executeToolCall(ctx, meeting, phase, round, prior, issues, state, binding, call)
			if callErr != nil {
				return "", callErr
			}
			conv = append(conv, llm.Message{
				Role:       "tool",
				ToolCallID: call.ID,
				Content:    resultContent,
			})
		}
	}
	return "", nil
}

func (e *MeetingEngine) executeToolCall(ctx context.Context, meeting store.Meeting, phase store.MeetingPhase, round int, prior []store.MeetingPhase, issues []store.UnresolvedIssue, state *speakRunState, binding toolBinding, call llm.ToolCall) (string, error) {
	e.broadcastToolStatus(meeting.ID, phase.PhaseKey, binding, "running", "")
	inv := tools.Invocation{
		Capability: binding.capability.Name,
		Arguments:  json.RawMessage(call.Arguments),
		Agent:      binding.spec,
		Context:    buildCallContext(meeting, phase, *state.allMessages, prior, issues, e.maxContextMessages),
	}
	result, err := binding.tool.Invoke(ctx, inv)
	if err != nil {
		e.broadcastToolStatus(meeting.ID, phase.PhaseKey, binding, "failed", err.Error())
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		sysMsg := buildSystemMessage(meeting.ID, phase, round, fmt.Sprintf("[工具调用失败: %s/%s: %v]", binding.spec.Name, binding.capability.Name, err))
		e.addAndBroadcastMessage(meeting.ID, &sysMsg)
		*state.allMessages = append(*state.allMessages, sysMsg)
		*state.phaseMessages = append(*state.phaseMessages, sysMsg)
		return fmt.Sprintf("工具调用失败: %v", err), nil
	}

	text := strings.TrimSpace(result.Text)
	if text == "" {
		text = strings.TrimSpace(string(result.Data))
	}
	toolMsg := store.Message{
		MeetingID:     meeting.ID,
		PhaseKey:      phase.PhaseKey,
		PhaseIndex:    phase.OrderIndex,
		Round:         round,
		SenderType:    store.SenderTypeTool,
		SenderAgentID: binding.spec.AgentID,
		SenderName:    binding.spec.Name,
		Role:          binding.spec.Role,
		Content:       text,
	}
	e.addAndBroadcastMessage(meeting.ID, &toolMsg)
	*state.allMessages = append(*state.allMessages, toolMsg)
	*state.phaseMessages = append(*state.phaseMessages, toolMsg)
	if state.hasContent != nil {
		*state.hasContent = true
	}
	e.broadcastToolStatus(meeting.ID, phase.PhaseKey, binding, "done", "")
	return truncateToolResult(text), nil
}

func (e *MeetingEngine) broadcastToolStatus(meetingID, phaseKey string, binding toolBinding, status, errMsg string) {
	agentID := binding.spec.AgentID
	name := binding.spec.Name
	toolType := binding.spec.ToolType
	e.broadcast(meetingID, protocol.ToolStatusEvent{
		Type:       protocol.TypeToolStatus,
		MeetingID:  meetingID,
		PhaseKey:   phaseKey,
		AgentID:    agentID,
		Name:       name,
		ToolType:   toolType,
		Capability: binding.capability.Name,
		Status:     status,
		Error:      errMsg,
	})
}

func truncateToolResult(s string) string {
	if len(s) <= maxToolResultBytes {
		return s
	}
	limit := maxToolResultBytes - len(toolResultSuffix)
	if limit < 0 {
		limit = 0
	}
	cut := s[:limit]
	for len(cut) > 0 && !utf8.ValidString(cut) {
		cut = cut[:len(cut)-1]
	}
	return cut + toolResultSuffix
}

func buildCallContext(meeting store.Meeting, phase store.MeetingPhase, allMessages []store.Message, priorArtifacts []store.MeetingPhase, issues []store.UnresolvedIssue, maxContextMessages int) tools.CallContext {
	phaseName := strings.TrimSpace(phase.PhaseName)
	if phaseName == "" {
		phaseName = phase.PhaseKey
	}
	kept, _ := trimRecentMessages(allMessages, maxContextMessages)
	transcript := make([]tools.TranscriptEntry, 0, len(kept))
	for _, m := range kept {
		transcript = append(transcript, tools.TranscriptEntry{
			SenderType: m.SenderType,
			SenderName: m.SenderName,
			Role:       m.Role,
			Content:    m.Content,
			PhaseKey:   m.PhaseKey,
			Round:      m.Round,
		})
	}
	artifacts := make([]tools.PhaseArtifactSummary, 0, len(priorArtifacts))
	for _, ph := range priorArtifacts {
		if ph.Artifact == nil {
			continue
		}
		a := ph.Artifact
		if strings.TrimSpace(a.Summary) == "" && len(a.KeyFindings) == 0 && len(a.Decisions) == 0 && len(a.UnresolvedIssues) == 0 {
			continue
		}
		pName := strings.TrimSpace(ph.PhaseName)
		if pName == "" {
			pName = ph.PhaseKey
		}
		artifacts = append(artifacts, tools.PhaseArtifactSummary{
			PhaseKey:         ph.PhaseKey,
			PhaseName:        pName,
			Summary:          a.Summary,
			KeyFindings:      append([]string(nil), a.KeyFindings...),
			Decisions:        append([]string(nil), a.Decisions...),
			UnresolvedIssues: append([]string(nil), a.UnresolvedIssues...),
		})
	}
	unresolved := make([]string, 0, len(issues))
	for _, it := range issues {
		if text := strings.TrimSpace(it.Text); text != "" {
			unresolved = append(unresolved, text)
		}
	}
	return tools.CallContext{
		MeetingID:        meeting.ID,
		Topic:            meeting.Topic,
		Agenda:           meeting.Agenda,
		Protocol:         meeting.Protocol,
		PhaseKey:         phase.PhaseKey,
		PhaseName:        phaseName,
		Goal:             strings.TrimSpace(phase.Goal),
		Instructions:     strings.TrimSpace(phase.Instructions),
		Transcript:       transcript,
		PriorArtifacts:   artifacts,
		UnresolvedIssues: unresolved,
	}
}

// synthesizeArtifact 生成阶段产物（解析失败重试 1 次）。
func (e *MeetingEngine) synthesizeArtifact(ctx context.Context, meeting store.Meeting, phase store.MeetingPhase, phaseMessages []store.Message, prior []store.MeetingPhase, issues []store.UnresolvedIssue) (store.PhaseArtifact, error) {
	if e.client == nil {
		return store.PhaseArtifact{}, errors.New("LLM 客户端未配置")
	}
	req := BuildPhaseArtifactPrompt(meeting, phase, phaseMessages, prior, issues)
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		if err := ctx.Err(); err != nil {
			return store.PhaseArtifact{}, err
		}
		out, err := e.client.Chat(ctx, req)
		if err != nil {
			lastErr = err
			if ctx.Err() != nil {
				return store.PhaseArtifact{}, ctx.Err()
			}
			continue
		}
		artifact, err := ParsePhaseArtifact(out)
		if err != nil {
			lastErr = err
			continue
		}
		return artifact, nil
	}
	if lastErr == nil {
		lastErr = errors.New("阶段产物生成失败")
	}
	return store.PhaseArtifact{}, lastErr
}

// completePhase 保存阶段产物、合并未决问题并将阶段置为 DONE 后广播。
func (e *MeetingEngine) completePhase(meetingID string, meeting *store.Meeting, phase *store.MeetingPhase, artifact store.PhaseArtifact) {
	now := e.now()
	dbc, cancel := e.dbCtx()
	if err := e.store.SavePhaseArtifact(dbc, meetingID, phase.PhaseKey, artifact); err != nil {
		log.Printf("[engine] meeting %s save artifact %s failed: %v", meetingID, phase.PhaseKey, err)
	}
	meeting.UnresolvedIssues = MergeUnresolvedIssues(meeting.UnresolvedIssues, artifact.UnresolvedIssues, phase.PhaseKey)
	if err := e.store.UpdateMeeting(dbc, meeting); err != nil {
		log.Printf("[engine] meeting %s update unresolved issues failed: %v", meetingID, err)
	}
	phase.Artifact = &artifact
	phase.Status = store.PhaseStatusDone
	phase.EndedAt = &now
	if err := e.store.UpdateMeetingPhase(dbc, phase); err != nil {
		log.Printf("[engine] meeting %s phase %s mark done failed: %v", meetingID, phase.PhaseKey, err)
	}
	cancel()
	e.broadcast(meetingID, protocol.PhaseArtifactEvent{
		Type:      protocol.TypePhaseArtifact,
		MeetingID: meetingID,
		PhaseKey:  phase.PhaseKey,
		Artifact:  artifact,
	})
	e.broadcastPhase(meetingID, *phase, store.PhaseStatusDone)
}

// finalizePhaseOnStop 在收到停止信号时处理当前阶段：有参与人或工具消息则用新 context 补产产物并 DONE，否则 SKIPPED。
func (e *MeetingEngine) finalizePhaseOnStop(meetingID string, meeting *store.Meeting, phase *store.MeetingPhase, phaseMessages []store.Message, prior []store.MeetingPhase, hasContent bool) {
	if !hasContent {
		now := e.now()
		phase.Status = store.PhaseStatusSkipped
		phase.EndedAt = &now
		dbc, cancel := e.dbCtx()
		if err := e.store.UpdateMeetingPhase(dbc, phase); err != nil {
			log.Printf("[engine] meeting %s phase %s mark skipped failed: %v", meetingID, phase.PhaseKey, err)
		}
		cancel()
		e.broadcastPhase(meetingID, *phase, store.PhaseStatusSkipped)
		return
	}

	artifactCtx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	artifact, err := e.synthesizeArtifact(artifactCtx, *meeting, *phase, phaseMessages, prior, meeting.UnresolvedIssues)
	if err != nil {
		artifact = store.PhaseArtifact{
			Summary:          "",
			KeyFindings:      []string{},
			Decisions:        []string{},
			UnresolvedIssues: []string{},
			Error:            err.Error(),
		}
	}
	e.completePhase(meetingID, meeting, phase, artifact)
}

// skipPhases 将 from 起尚未完成/跳过的阶段标记为 SKIPPED。
func (e *MeetingEngine) skipPhases(meetingID string, phases []store.MeetingPhase, from int) {
	for i := from; i < len(phases); i++ {
		ph := &phases[i]
		if ph.Status == store.PhaseStatusDone || ph.Status == store.PhaseStatusSkipped {
			continue
		}
		now := e.now()
		ph.Status = store.PhaseStatusSkipped
		ph.EndedAt = &now
		dbc, cancel := e.dbCtx()
		if err := e.store.UpdateMeetingPhase(dbc, ph); err != nil {
			log.Printf("[engine] meeting %s phase %s mark skipped failed: %v", meetingID, ph.PhaseKey, err)
		}
		cancel()
		e.broadcastPhase(meetingID, *ph, store.PhaseStatusSkipped)
	}
}

func (e *MeetingEngine) addAndBroadcastMessage(meetingID string, msg *store.Message) {
	dbc, cancel := e.dbCtx()
	if err := e.store.AddMessage(dbc, msg); err != nil {
		log.Printf("[engine] meeting %s add message failed: %v", meetingID, err)
	}
	cancel()
	e.broadcast(meetingID, protocol.MessageCreatedEvent{
		Type:      protocol.TypeMessageCreated,
		MeetingID: meetingID,
		Message:   *msg,
	})
}

func buildSystemMessage(meetingID string, phase store.MeetingPhase, round int, content string) store.Message {
	return store.Message{
		MeetingID:     meetingID,
		PhaseKey:      phase.PhaseKey,
		PhaseIndex:    phase.OrderIndex,
		Round:         round,
		SenderType:    store.SenderTypeSystem,
		SenderAgentID: "",
		SenderName:    "系统",
		Role:          "system",
		Content:       content,
	}
}

// runSummary 执行最终总结流程：SUMMARIZING → LLM + 解析（失败重试 1 次）→ 落库并广播 → AWAITING_CONFIRMATION；失败置 FAILED。
func (e *MeetingEngine) runSummary(meetingID string, rm *runningMeeting) error {
	_ = rm
	ctx := context.Background()

	dbc, cancel := e.dbCtx()
	detail, err := e.store.GetMeetingDetail(dbc, meetingID)
	cancel()
	if err != nil {
		return fmt.Errorf("读取会议详情失败: %w", err)
	}

	if detail.Status != store.MeetingStatusSummarizing {
		detail.Status = store.MeetingStatusSummarizing
		dbc, cancel := e.dbCtx()
		err := e.store.UpdateMeeting(dbc, &detail.Meeting)
		cancel()
		if err != nil {
			return fmt.Errorf("更新会议状态失败: %w", err)
		}
		e.broadcastStatus(meetingID, store.MeetingStatusSummarizing, detail.CurrentPhaseKey)
	}

	templateChecks := []string{}
	if def, ok := GetProtocol(detail.Protocol); ok {
		templateChecks = def.CompletionChecks
	} else if def, ok := GetProtocol(DefaultProtocol); ok {
		templateChecks = def.CompletionChecks
	}

	req := BuildSummaryPrompt(detail.Meeting, detail.Participants, detail.Phases, detail.Messages, detail.UnresolvedIssues, templateChecks)

	var result SummaryResult
	var lastErr error
	if e.client == nil {
		lastErr = errors.New("LLM 客户端未配置")
	} else {
		for attempt := 0; attempt < 2; attempt++ {
			out, err := e.client.Chat(ctx, req)
			if err != nil {
				lastErr = err
				continue
			}
			parsed, err := ParseSummary(out)
			if err != nil {
				lastErr = err
				continue
			}
			result = parsed
			lastErr = nil
			break
		}
	}
	if lastErr != nil {
		e.failMeeting(meetingID, &detail.Meeting, lastErr)
		return lastErr
	}

	validAgentIDs := make(map[string]bool, len(detail.Participants))
	for _, p := range detail.Participants {
		if id := strings.TrimSpace(p.AgentID); id != "" {
			validAgentIDs[id] = true
		}
	}
	actionItems := NormalizeSummaryActionItems(result.ActionItems, validAgentIDs)
	for i := range actionItems {
		actionItems[i].MeetingID = meetingID
	}
	mergedIssues := MergeUnresolvedIssues(detail.UnresolvedIssues, result.UnresolvedIssues, "final")
	completionCheck := NormalizeCompletionCheck(templateChecks, result.CompletionCheck)

	// 删除旧待办后重建，保证重复总结/重试幂等。
	if existingItems, err := e.store.ListActionItemsByMeeting(ctx, meetingID); err != nil {
		log.Printf("[engine] meeting %s list existing action items failed: %v", meetingID, err)
	} else {
		for _, it := range existingItems {
			if err := e.store.DeleteActionItem(ctx, it.ID); err != nil {
				log.Printf("[engine] meeting %s delete old action item %s failed: %v", meetingID, it.ID, err)
			}
		}
	}

	now := e.now()
	detail.Summary = result.Summary
	detail.KeyPoints = result.KeyPoints
	detail.Decisions = result.Decisions
	detail.UnresolvedIssues = mergedIssues
	detail.CompletionCheck = completionCheck
	detail.Status = store.MeetingStatusAwaitingConfirmation
	detail.EndedAt = &now

	dbc, cancel = e.dbCtx()
	err = e.store.CreateActionItems(dbc, actionItems)
	cancel()
	if err != nil {
		e.failMeeting(meetingID, &detail.Meeting, err)
		return fmt.Errorf("创建待办失败: %w", err)
	}

	dbc, cancel = e.dbCtx()
	err = e.store.UpdateMeeting(dbc, &detail.Meeting)
	cancel()
	if err != nil {
		e.failMeeting(meetingID, &detail.Meeting, err)
		return fmt.Errorf("保存会议总结失败: %w", err)
	}

	e.broadcast(meetingID, protocol.MeetingSummaryEvent{
		Type:             protocol.TypeMeetingSummary,
		MeetingID:        meetingID,
		Summary:          detail.Summary,
		KeyPoints:        detail.KeyPoints,
		Decisions:        detail.Decisions,
		UnresolvedIssues: detail.UnresolvedIssues,
		CompletionCheck:  detail.CompletionCheck,
		ActionItems:      actionItems,
	})
	e.broadcast(meetingID, protocol.ActionItemsUpdatedEvent{
		Type:        protocol.TypeActionItemsUpdated,
		MeetingID:   meetingID,
		ActionItems: actionItems,
	})
	e.broadcastStatus(meetingID, store.MeetingStatusAwaitingConfirmation, detail.CurrentPhaseKey)
	return nil
}

func (e *MeetingEngine) failMeeting(meetingID string, meeting *store.Meeting, cause error) {
	now := e.now()
	meeting.Status = store.MeetingStatusFailed
	meeting.EndedAt = &now
	dbc, cancel := e.dbCtx()
	if err := e.store.UpdateMeeting(dbc, meeting); err != nil {
		log.Printf("[engine] meeting %s mark failed error: %v", meetingID, err)
	}
	cancel()
	message := "会议总结失败"
	if cause != nil {
		message += ": " + cause.Error()
	}
	e.broadcast(meetingID, protocol.ErrorEvent{
		Type:      protocol.TypeError,
		MeetingID: meetingID,
		Message:   message,
	})
	e.broadcastStatus(meetingID, store.MeetingStatusFailed, meeting.CurrentPhaseKey)
}

// Confirm 人工确认并开工：仅允许 AWAITING_CONFIRMATION。
func (e *MeetingEngine) Confirm(ctx context.Context, meetingID string, payload ConfirmPayload) error {
	meeting, err := e.store.GetMeeting(ctx, meetingID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("会议不存在或已删除")
		}
		return fmt.Errorf("读取会议失败: %w", err)
	}
	if meeting.Status != store.MeetingStatusAwaitingConfirmation {
		return fmt.Errorf("当前会议尚未完成总结，无法确认开工")
	}

	participants, err := e.store.ListMeetingParticipants(ctx, meetingID)
	if err != nil {
		return fmt.Errorf("读取会议参与人失败: %w", err)
	}
	validAgentIDs := make(map[string]bool, len(participants))
	for _, p := range participants {
		if id := strings.TrimSpace(p.AgentID); id != "" {
			validAgentIDs[id] = true
		}
	}
	existingItems, err := e.store.ListActionItemsByMeeting(ctx, meetingID)
	if err != nil {
		return fmt.Errorf("读取待办失败: %w", err)
	}

	// 校验并计算最终待办（全部校验通过后才落库）。
	var finalItems []store.ActionItem
	if payload.ActionItems == nil {
		finalItems = make([]store.ActionItem, 0, len(existingItems))
		for _, it := range existingItems {
			it.Status = store.ActionItemStatusOpen
			finalItems = append(finalItems, it)
		}
	} else {
		byID := make(map[string]store.ActionItem, len(existingItems))
		for _, it := range existingItems {
			byID[it.ID] = it
		}
		submitted := *payload.ActionItems
		seen := make(map[string]bool, len(submitted))
		finalItems = make([]store.ActionItem, 0, len(submitted))
		for _, reqItem := range submitted {
			id := strings.TrimSpace(reqItem.ID)
			if id == "" {
				return fmt.Errorf("待办 ID 不能为空，参数错误")
			}
			existing, ok := byID[id]
			if !ok {
				return fmt.Errorf("待办 ID 无效，参数错误")
			}
			if seen[id] {
				return fmt.Errorf("待办列表包含相同 ID，参数错误")
			}
			seen[id] = true
			assignee := strings.TrimSpace(reqItem.AssigneeAgentID)
			if assignee != "" && !validAgentIDs[assignee] {
				return fmt.Errorf("待办负责人无效，参数错误")
			}
			priority := strings.ToLower(strings.TrimSpace(reqItem.Priority))
			switch priority {
			case store.PriorityHigh, store.PriorityMedium, store.PriorityLow:
			default:
				return fmt.Errorf("待办优先级无效，必须为 high/medium/low")
			}
			title := strings.TrimSpace(reqItem.Title)
			if title == "" {
				title = "待办事项"
			}
			existing.Title = title
			existing.Description = strings.TrimSpace(reqItem.Description)
			existing.AssigneeAgentID = assignee
			existing.Priority = priority
			existing.Status = store.ActionItemStatusOpen
			finalItems = append(finalItems, existing)
		}
	}

	summaryEdited := false
	if payload.Summary != nil {
		meeting.Summary = strings.TrimSpace(*payload.Summary)
		summaryEdited = true
	}
	if payload.KeyPoints != nil {
		meeting.KeyPoints = normalizeStringSlice(*payload.KeyPoints)
		summaryEdited = true
	}
	if payload.Decisions != nil {
		meeting.Decisions = normalizeStringSlice(*payload.Decisions)
		summaryEdited = true
	}
	if payload.UnresolvedIssues != nil {
		meeting.UnresolvedIssues = normalizeConfirmIssues(*payload.UnresolvedIssues)
		summaryEdited = true
	}

	// 落库待办：更新保留项，删除未提交的旧待办。
	keepIDs := make(map[string]bool, len(finalItems))
	for i := range finalItems {
		keepIDs[finalItems[i].ID] = true
		if err := e.store.UpdateActionItem(ctx, &finalItems[i]); err != nil {
			return fmt.Errorf("更新待办失败: %w", err)
		}
	}
	for _, it := range existingItems {
		if keepIDs[it.ID] {
			continue
		}
		if err := e.store.DeleteActionItem(ctx, it.ID); err != nil {
			return fmt.Errorf("删除待办失败: %w", err)
		}
	}

	now := e.now()
	meeting.Status = store.MeetingStatusConfirmed
	meeting.EndedAt = &now
	if err := e.store.UpdateMeeting(ctx, meeting); err != nil {
		return fmt.Errorf("更新会议状态失败: %w", err)
	}

	e.broadcastStatus(meetingID, store.MeetingStatusConfirmed, meeting.CurrentPhaseKey)
	if summaryEdited {
		e.broadcast(meetingID, protocol.MeetingSummaryEvent{
			Type:             protocol.TypeMeetingSummary,
			MeetingID:        meetingID,
			Summary:          meeting.Summary,
			KeyPoints:        meeting.KeyPoints,
			Decisions:        meeting.Decisions,
			UnresolvedIssues: meeting.UnresolvedIssues,
			CompletionCheck:  meeting.CompletionCheck,
			ActionItems:      finalItems,
		})
	}
	e.broadcast(meetingID, protocol.ActionItemsUpdatedEvent{
		Type:        protocol.TypeActionItemsUpdated,
		MeetingID:   meetingID,
		ActionItems: finalItems,
	})
	if err := e.sink.Publish(ctx, finalItems); err != nil {
		return fmt.Errorf("发布开工任务失败: %w", err)
	}
	return nil
}

// normalizeConfirmIssues 归一化人工提交的未决问题：补齐 ID/status、按文本去重、过滤空项。
func normalizeConfirmIssues(items []store.UnresolvedIssue) []store.UnresolvedIssue {
	result := make([]store.UnresolvedIssue, 0, len(items))
	seen := make(map[string]bool, len(items))
	for _, it := range items {
		text := strings.TrimSpace(it.Text)
		if text == "" || seen[text] {
			continue
		}
		seen[text] = true
		id := strings.TrimSpace(it.ID)
		if id == "" {
			id = uuid.NewString()
		}
		status := strings.ToLower(strings.TrimSpace(it.Status))
		if status != store.UnresolvedIssueStatusResolved {
			status = store.UnresolvedIssueStatusOpen
		}
		result = append(result, store.UnresolvedIssue{
			ID:       id,
			Text:     text,
			PhaseKey: strings.TrimSpace(it.PhaseKey),
			Status:   status,
		})
	}
	return result
}

// RecoverInterrupted 在服务启动时将残留的 RUNNING/SUMMARIZING 会议置为 FAILED，
// 其 RUNNING 阶段置为 SKIPPED，保留已落库的阶段产物与消息；不广播。
func (e *MeetingEngine) RecoverInterrupted(ctx context.Context) error {
	envs, err := e.store.ListEnvironments(ctx)
	if err != nil {
		return fmt.Errorf("恢复中断会议: 列出环境失败: %w", err)
	}
	var firstErr error
	recordErr := func(err error) {
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	for _, env := range envs {
		meetings, err := e.store.ListMeetingsByEnvironment(ctx, env.ID)
		if err != nil {
			recordErr(err)
			continue
		}
		for i := range meetings {
			m := meetings[i]
			if m.Status != store.MeetingStatusRunning && m.Status != store.MeetingStatusSummarizing {
				continue
			}
			now := e.now()
			m.Status = store.MeetingStatusFailed
			if m.EndedAt == nil {
				m.EndedAt = &now
			}
			if err := e.store.UpdateMeeting(ctx, &m); err != nil {
				recordErr(err)
				continue
			}
			phases, err := e.store.ListMeetingPhases(ctx, m.ID)
			if err != nil {
				recordErr(err)
				continue
			}
			for j := range phases {
				ph := phases[j]
				if ph.Status != store.PhaseStatusRunning {
					continue
				}
				ph.Status = store.PhaseStatusSkipped
				if ph.EndedAt == nil {
					ph.EndedAt = &now
				}
				recordErr(e.store.UpdateMeetingPhase(ctx, &ph))
			}
		}
	}
	return firstErr
}

// speakingOrder 返回按 speakOrder 排序的参与人顺序；配置主持人时主持人移至最后。
func speakingOrder(participants []store.MeetingParticipant, hostAgentID string) []store.MeetingParticipant {
	ordered := append([]store.MeetingParticipant(nil), participants...)
	sort.SliceStable(ordered, func(i, j int) bool {
		return ordered[i].SpeakOrder < ordered[j].SpeakOrder
	})
	if hostAgentID == "" {
		return ordered
	}
	hostIdx := -1
	for i, p := range ordered {
		if p.AgentID != "" && p.AgentID == hostAgentID {
			hostIdx = i
			break
		}
	}
	if hostIdx >= 0 && hostIdx != len(ordered)-1 {
		host := ordered[hostIdx]
		copy(ordered[hostIdx:], ordered[hostIdx+1:])
		ordered[len(ordered)-1] = host
	}
	return ordered
}
