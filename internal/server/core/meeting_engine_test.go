package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"agentplatform/internal/llm"
	"agentplatform/internal/protocol"
	"agentplatform/internal/server/ws"
	"agentplatform/internal/store"
	"agentplatform/internal/tools"
)

// ---------- 测试夹具 ----------

type engineFixture struct {
	t    *testing.T
	st   *store.Store
	env  store.Environment
	host store.Agent
	pm   store.Agent
	dev  store.Agent
}

func newEngineFixture(t *testing.T) *engineFixture {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "engine.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	if err := st.Migrate(context.Background()); err != nil {
		_ = st.Close()
		t.Fatalf("migrate: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	ctx := context.Background()
	env := store.Environment{Name: "产品周会", Description: "测试环境"}
	if err := st.CreateEnvironment(ctx, &env); err != nil {
		t.Fatalf("create environment: %v", err)
	}
	host := store.Agent{Name: "项目经理", Role: "主持人/项目经理", Responsibilities: "主持会议", SystemPrompt: "你是主持人"}
	pm := store.Agent{Name: "产品经理", Role: "产品经理", Responsibilities: "梳理需求", SystemPrompt: "你是产品经理"}
	dev := store.Agent{Name: "研发负责人", Role: "研发负责人", Responsibilities: "评估技术", SystemPrompt: "你是研发"}
	for _, a := range []*store.Agent{&host, &pm, &dev} {
		if err := st.CreateAgent(ctx, a); err != nil {
			t.Fatalf("create agent: %v", err)
		}
		if err := st.AddEnvironmentMember(ctx, &store.EnvironmentMember{EnvironmentID: env.ID, AgentID: a.ID}); err != nil {
			t.Fatalf("add member: %v", err)
		}
	}
	return &engineFixture{t: t, st: st, env: env, host: host, pm: pm, dev: dev}
}

func (f *engineFixture) participant(a store.Agent, role string, order int) store.MeetingParticipant {
	if role == "" {
		role = a.Role
	}
	return store.MeetingParticipant{
		AgentID:          a.ID,
		Name:             a.Name,
		Role:             role,
		Responsibilities: a.Responsibilities,
		SystemPrompt:     a.SystemPrompt,
		SpeakOrder:       order,
		RoleSource:       store.RoleSourceAgent,
	}
}

func (f *engineFixture) createMeeting(topic, protocol string, phaseRounds int, hostAgentID string, participants []store.MeetingParticipant) *store.Meeting {
	f.t.Helper()
	return f.createMeetingWithTools(topic, protocol, phaseRounds, hostAgentID, participants, nil)
}

func (f *engineFixture) createMeetingWithTools(topic, protocol string, phaseRounds int, hostAgentID string, participants []store.MeetingParticipant, toolAgents []store.Agent) *store.Meeting {
	f.t.Helper()
	if protocol == "" {
		protocol = store.ProtocolPlanning
	}
	if phaseRounds <= 0 {
		phaseRounds = 1
	}
	def, ok := GetProtocol(protocol)
	if !ok {
		f.t.Fatalf("unknown protocol %q", protocol)
	}
	phases := make([]store.MeetingPhase, 0, len(def.Phases))
	for i, ph := range def.Phases {
		phases = append(phases, store.MeetingPhase{
			PhaseKey:     ph.Key,
			PhaseName:    ph.Name,
			OrderIndex:   i,
			Goal:         ph.Goal,
			Instructions: ph.Instructions,
			Status:       store.PhaseStatusPending,
		})
	}
	m := &store.Meeting{
		EnvironmentID:    f.env.ID,
		Topic:            topic,
		Agenda:           "确认目标与排期",
		Protocol:         protocol,
		ProtocolReason:   "测试路由理由",
		ProtocolSource:   store.ProtocolSourceAuto,
		RoleMode:         store.RoleModeManual,
		PhaseRounds:      phaseRounds,
		HostAgentID:      hostAgentID,
		Status:           store.MeetingStatusDraft,
		KeyPoints:        []string{},
		Decisions:        []string{},
		UnresolvedIssues: []store.UnresolvedIssue{},
		CompletionCheck:  []store.CompletionCheckItem{},
	}
	ps := append([]store.MeetingParticipant(nil), participants...)
	tools := make([]store.MeetingTool, 0, len(toolAgents))
	for i, agent := range toolAgents {
		tools = append(tools, store.MeetingTool{
			AgentID:          agent.ID,
			Name:             agent.Name,
			Role:             agent.Role,
			Responsibilities: agent.Responsibilities,
			SystemPrompt:     agent.SystemPrompt,
			ToolType:         agent.ToolType,
			ToolConfig:       agent.ToolConfig,
			Model:            agent.Model,
			Temperature:      agent.Temperature,
			OrderIndex:       i,
		})
	}
	if err := f.st.CreateMeeting(context.Background(), m, ps, phases, tools); err != nil {
		f.t.Fatalf("create meeting: %v", err)
	}
	return m
}

func (f *engineFixture) createToolAgent(name, role, toolType string, config string) store.Agent {
	f.t.Helper()
	if strings.TrimSpace(config) == "" {
		config = "{}"
	}
	agent := store.Agent{
		Name:             name,
		Role:             role,
		Responsibilities: name + "职责",
		SystemPrompt:     name + "提示词",
		Model:            "gpt-tool",
		Temperature:      0.2,
		ToolType:         toolType,
		ToolConfig:       json.RawMessage(config),
	}
	if err := f.st.CreateAgent(context.Background(), &agent); err != nil {
		f.t.Fatalf("create tool agent %q: %v", name, err)
	}
	return agent
}

func (f *engineFixture) startAndAwaitWithRegistry(t *testing.T, client llm.Client, registry *tools.Registry, meeting *store.Meeting) (*MeetingEngine, *store.MeetingDetail) {
	t.Helper()
	engine := NewMeetingEngine(f.st, client, nil, 40, nil, registry)
	if err := engine.Start(context.Background(), meeting.ID); err != nil {
		t.Fatalf("Start: %v", err)
	}
	detail := waitForStatus(t, f.st, meeting.ID, store.MeetingStatusAwaitingConfirmation, 10*time.Second)
	return engine, detail
}

func (f *engineFixture) startAndAwait(t *testing.T, client llm.Client, sink TaskSink, meeting *store.Meeting) (*MeetingEngine, *store.MeetingDetail) {
	t.Helper()
	engine := NewMeetingEngine(f.st, client, nil, 40, sink, nil)
	if err := engine.Start(context.Background(), meeting.ID); err != nil {
		t.Fatalf("Start: %v", err)
	}
	detail := waitForStatus(t, f.st, meeting.ID, store.MeetingStatusAwaitingConfirmation, 5*time.Second)
	return engine, detail
}

func waitForStatus(t *testing.T, st *store.Store, meetingID, want string, timeout time.Duration) *store.MeetingDetail {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var last *store.MeetingDetail
	for time.Now().Before(deadline) {
		d, err := st.GetMeetingDetail(context.Background(), meetingID)
		if err == nil {
			last = d
			if d.Status == want {
				return d
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	status := "<nil>"
	if last != nil {
		status = last.Status
	}
	t.Fatalf("meeting %s status = %q, want %q within %v", meetingID, status, want, timeout)
	return nil
}

// ---------- Fake LLM ----------

type engineFakeLLM struct {
	mu         sync.Mutex
	chatFn     func(ctx context.Context, req llm.ChatRequest) (string, error)
	streamFn   func(ctx context.Context, req llm.ChatRequest, onDelta func(string) error) (string, error)
	toolFn     func(ctx context.Context, req llm.ChatRequest, onDelta func(string) error) (llm.AssistantTurn, error)
	chatReqs   []llm.ChatRequest
	streamReqs []llm.ChatRequest
	toolReqs   []llm.ChatRequest
}

func newEngineFake() *engineFakeLLM {
	f := &engineFakeLLM{}
	f.SetStreamFn(defaultSpeechStream)
	return f
}

func (f *engineFakeLLM) SetChatFn(fn func(ctx context.Context, req llm.ChatRequest) (string, error)) {
	f.mu.Lock()
	f.chatFn = fn
	f.mu.Unlock()
}

func (f *engineFakeLLM) SetStreamFn(fn func(ctx context.Context, req llm.ChatRequest, onDelta func(string) error) (string, error)) {
	f.mu.Lock()
	f.streamFn = fn
	f.mu.Unlock()
}

func (f *engineFakeLLM) SetToolFn(fn func(ctx context.Context, req llm.ChatRequest, onDelta func(string) error) (llm.AssistantTurn, error)) {
	f.mu.Lock()
	f.toolFn = fn
	f.mu.Unlock()
}

func (f *engineFakeLLM) ChatWithTools(ctx context.Context, req llm.ChatRequest, onDelta func(delta string) error) (llm.AssistantTurn, error) {
	f.mu.Lock()
	fn := f.toolFn
	f.toolReqs = append(f.toolReqs, req)
	f.mu.Unlock()
	if fn == nil {
		return llm.AssistantTurn{}, errors.New("fake llm: tool chat not configured")
	}
	return fn(ctx, req, onDelta)
}

func (f *engineFakeLLM) toolRequests() []llm.ChatRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]llm.ChatRequest(nil), f.toolReqs...)
}

func (f *engineFakeLLM) Chat(ctx context.Context, req llm.ChatRequest) (string, error) {
	f.mu.Lock()
	fn := f.chatFn
	f.chatReqs = append(f.chatReqs, req)
	f.mu.Unlock()
	if fn == nil {
		return "", errors.New("fake llm: chat not configured")
	}
	return fn(ctx, req)
}

func (f *engineFakeLLM) ChatStream(ctx context.Context, req llm.ChatRequest, onDelta func(string) error) (string, error) {
	f.mu.Lock()
	fn := f.streamFn
	f.streamReqs = append(f.streamReqs, req)
	f.mu.Unlock()
	if fn == nil {
		return "", errors.New("fake llm: stream not configured")
	}
	return fn(ctx, req, onDelta)
}

func (f *engineFakeLLM) requestsByKind(kind string, stream bool) []llm.ChatRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	src := f.chatReqs
	if stream {
		src = f.streamReqs
	}
	out := make([]llm.ChatRequest, 0)
	for _, req := range src {
		if req.Kind == kind {
			out = append(out, req)
		}
	}
	return out
}

func defaultSpeechStream(ctx context.Context, req llm.ChatRequest, onDelta func(string) error) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	text := fmt.Sprintf("%s在%s阶段的发言", req.Hints.AgentName, req.Hints.PhaseKey)
	if onDelta != nil {
		if err := onDelta(text); err != nil {
			return "", err
		}
	}
	return text, nil
}

func defaultArtifactJSON(phaseKey string) string {
	payload := map[string]any{
		"summary":          "阶段小结-" + phaseKey,
		"keyFindings":      []string{"关键发现-" + phaseKey},
		"decisions":        []string{"阶段决议-" + phaseKey},
		"unresolvedIssues": []string{"通用未决问题"},
	}
	b, _ := json.Marshal(payload)
	return string(b)
}

func defaultSummaryJSON(validAgentID string, checks []string) string {
	checkItem := "目标与范围明确"
	if len(checks) > 0 {
		checkItem = checks[0]
	}
	payload := map[string]any{
		"summary":          "会议总结：达成共识",
		"keyPoints":        []string{"要点1", "要点2"},
		"decisions":        []string{"决议1"},
		"unresolvedIssues": []string{"通用未决问题", "最终未决问题"},
		"completionCheck": []map[string]any{
			{"item": checkItem, "passed": true, "note": "ok"},
		},
		"actionItems": []map[string]any{
			{"title": "任务A", "description": "描述A", "assigneeAgentId": validAgentID, "priority": "high"},
			{"title": "任务B", "description": "描述B", "assigneeAgentId": "ghost-agent-id", "priority": "urgent"},
			{"title": "", "description": "描述C", "assigneeAgentId": nil, "priority": "low"},
		},
	}
	b, _ := json.Marshal(payload)
	return string(b)
}

func newDefaultEngineFake(validAgentID string) *engineFakeLLM {
	f := newEngineFake()
	f.SetChatFn(func(ctx context.Context, req llm.ChatRequest) (string, error) {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		switch req.Kind {
		case llm.KindPhaseArtifact:
			return defaultArtifactJSON(req.Hints.PhaseKey), nil
		case llm.KindSummary:
			return defaultSummaryJSON(validAgentID, req.Hints.CompletionCheckItems), nil
		default:
			return "", fmt.Errorf("unexpected chat kind %q", req.Kind)
		}
	})
	return f
}

// ---------- 记录型 TaskSink ----------

type recordingSink struct {
	mu        sync.Mutex
	published [][]store.ActionItem
}

func (s *recordingSink) Publish(ctx context.Context, items []store.ActionItem) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := append([]store.ActionItem(nil), items...)
	s.published = append(s.published, cp)
	return nil
}

func (s *recordingSink) snapshot() [][]store.ActionItem {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([][]store.ActionItem(nil), s.published...)
}

// ---------- Hub 订阅辅助 ----------

type hubEventCollector struct {
	mu     sync.Mutex
	events []map[string]any
}

func (c *hubEventCollector) add(ev map[string]any) {
	c.mu.Lock()
	c.events = append(c.events, ev)
	c.mu.Unlock()
}

func (c *hubEventCollector) snapshot() []map[string]any {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]map[string]any(nil), c.events...)
}

func subscribeHub(t *testing.T, hub *ws.Hub, meetingID string) *hubEventCollector {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(hub.HandleWebSocket))
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		srv.Close()
		t.Fatalf("dial ws: %v", err)
	}
	if err := conn.WriteJSON(protocol.ClientMessage{Type: protocol.TypeSubscribe, MeetingID: meetingID}); err != nil {
		_ = conn.Close()
		srv.Close()
		t.Fatalf("send subscribe: %v", err)
	}
	col := &hubEventCollector{}
	go func() {
		for {
			var ev map[string]any
			if err := conn.ReadJSON(&ev); err != nil {
				return
			}
			col.add(ev)
		}
	}()
	t.Cleanup(func() {
		_ = conn.Close()
		srv.Close()
	})
	time.Sleep(100 * time.Millisecond)
	return col
}

func waitForEvent(t *testing.T, col *hubEventCollector, desc string, pred func(ev map[string]any) bool, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		for _, ev := range col.snapshot() {
			if pred(ev) {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Errorf("ws event not received: %s; collected=%d events", desc, len(col.snapshot()))
}

// ---------- 全流程 ----------

func TestMeetingEngineFullFlowManualWithHost(t *testing.T) {
	f := newEngineFixture(t)
	participants := []store.MeetingParticipant{
		f.participant(f.pm, "产品经理", 0),
		f.participant(f.dev, "研发负责人", 1),
		f.participant(f.host, "主持人/项目经理", 2),
	}
	meeting := f.createMeeting("Q1 版本上线计划", store.ProtocolPlanning, 1, f.host.ID, participants)
	fake := newDefaultEngineFake(f.pm.ID)
	hub := ws.NewHub()
	engine := NewMeetingEngine(f.st, fake, hub, 10, nil, nil)
	col := subscribeHub(t, hub, meeting.ID)

	if err := engine.Start(context.Background(), meeting.ID); err != nil {
		t.Fatalf("Start: %v", err)
	}
	detail := waitForStatus(t, f.st, meeting.ID, store.MeetingStatusAwaitingConfirmation, 5*time.Second)

	waitForEvent(t, col, "meeting.status AWAITING_CONFIRMATION", func(ev map[string]any) bool {
		return ev["type"] == protocol.TypeMeetingStatus && ev["status"] == store.MeetingStatusAwaitingConfirmation
	}, 2*time.Second)
	waitForEvent(t, col, "action_items.updated", func(ev map[string]any) bool {
		return ev["type"] == protocol.TypeActionItemsUpdated
	}, 2*time.Second)
	types := map[string]bool{}
	for _, ev := range col.snapshot() {
		if typ, ok := ev["type"].(string); ok {
			types[typ] = true
		}
	}
	for _, want := range []string{
		protocol.TypeMeetingStatus, protocol.TypeMeetingPhase, protocol.TypePhaseArtifact,
		protocol.TypeMessageDelta, protocol.TypeMessageCreated, protocol.TypeMeetingSummary,
		protocol.TypeActionItemsUpdated,
	} {
		if !types[want] {
			t.Errorf("missing ws event type %q in %v", want, types)
		}
	}

	if detail.Status != store.MeetingStatusAwaitingConfirmation {
		t.Fatalf("status = %q", detail.Status)
	}
	if detail.Summary != "会议总结：达成共识" || len(detail.KeyPoints) != 2 || len(detail.Decisions) != 1 {
		t.Errorf("summary fields mismatch: summary=%q keyPoints=%v decisions=%v", detail.Summary, detail.KeyPoints, detail.Decisions)
	}
	if detail.StartedAt == nil || detail.EndedAt == nil || detail.CurrentPhaseKey != "converge" {
		t.Errorf("time/currentPhase mismatch: started=%v ended=%v current=%q", detail.StartedAt, detail.EndedAt, detail.CurrentPhaseKey)
	}

	// 4 阶段顺序执行、均有产物。
	wantOrder := []string{"产品经理", "研发负责人", "项目经理"}
	wantIDs := []string{f.pm.ID, f.dev.ID, f.host.ID}
	if len(detail.Phases) != 4 {
		t.Fatalf("phases len = %d, want 4", len(detail.Phases))
	}
	for i, ph := range detail.Phases {
		if ph.Status != store.PhaseStatusDone || ph.Artifact == nil {
			t.Errorf("phase[%d] status/artifact mismatch: status=%q artifact=%v", i, ph.Status, ph.Artifact)
			continue
		}
		if ph.Artifact.Summary != "阶段小结-"+ph.PhaseKey || ph.Artifact.Error != "" {
			t.Errorf("phase[%d] artifact mismatch: %+v", i, ph.Artifact)
		}
		if len(ph.Artifact.KeyFindings) != 1 || len(ph.Artifact.Decisions) != 1 || len(ph.Artifact.UnresolvedIssues) != 1 {
			t.Errorf("phase[%d] artifact arrays mismatch: %+v", i, ph.Artifact)
		}
	}
	// 消息：4 阶段 × 3 人，主持人每轮最后。
	if len(detail.Messages) != 4*3 {
		t.Fatalf("messages len = %d, want 12", len(detail.Messages))
	}
	for pi, ph := range detail.Phases {
		for k := 0; k < 3; k++ {
			msg := detail.Messages[pi*3+k]
			if msg.PhaseKey != ph.PhaseKey || msg.PhaseIndex != pi || msg.Round != 1 || msg.SenderType != store.SenderTypeAgent {
				t.Errorf("message[%d][%d] meta mismatch: %+v", pi, k, msg)
			}
			if msg.SenderName != wantOrder[k] || msg.SenderAgentID != wantIDs[k] {
				t.Errorf("message[%d][%d] sender = %q/%q, want %q/%q", pi, k, msg.SenderName, msg.SenderAgentID, wantOrder[k], wantIDs[k])
			}
			if strings.TrimSpace(msg.Content) == "" || msg.ID == "" {
				t.Errorf("message[%d][%d] content/id empty: %+v", pi, k, msg)
			}
		}
	}

	// 未决问题合并且去重：通用未决问题（frame）+ 最终未决问题（final）。
	if len(detail.UnresolvedIssues) != 2 {
		t.Fatalf("unresolvedIssues len = %d, want 2: %+v", len(detail.UnresolvedIssues), detail.UnresolvedIssues)
	}
	if detail.UnresolvedIssues[0].Text != "通用未决问题" || detail.UnresolvedIssues[0].PhaseKey != "frame" ||
		detail.UnresolvedIssues[0].Status != store.UnresolvedIssueStatusOpen || detail.UnresolvedIssues[0].ID == "" {
		t.Errorf("unresolved[0] mismatch: %+v", detail.UnresolvedIssues[0])
	}
	if detail.UnresolvedIssues[1].Text != "最终未决问题" || detail.UnresolvedIssues[1].PhaseKey != "final" ||
		detail.UnresolvedIssues[1].Status != store.UnresolvedIssueStatusOpen || detail.UnresolvedIssues[1].ID == "" {
		t.Errorf("unresolved[1] mismatch: %+v", detail.UnresolvedIssues[1])
	}

	// 完成检查按 planning 模板补齐。
	if len(detail.CompletionCheck) != 3 {
		t.Fatalf("completionCheck len = %d, want 3: %+v", len(detail.CompletionCheck), detail.CompletionCheck)
	}
	if detail.CompletionCheck[0].Item != "目标与范围明确" || !detail.CompletionCheck[0].Passed || detail.CompletionCheck[0].Note != "ok" {
		t.Errorf("completionCheck[0] mismatch: %+v", detail.CompletionCheck[0])
	}
	if detail.CompletionCheck[1].Item != "关键步骤有负责人" || detail.CompletionCheck[1].Passed || detail.CompletionCheck[1].Note != "未评估" {
		t.Errorf("completionCheck[1] mismatch: %+v", detail.CompletionCheck[1])
	}
	if detail.CompletionCheck[2].Item != "风险与依赖已列出" || detail.CompletionCheck[2].Passed || detail.CompletionCheck[2].Note != "未评估" {
		t.Errorf("completionCheck[2] mismatch: %+v", detail.CompletionCheck[2])
	}

	// 待办归一化：负责人映射/非法置空/优先级归一化/空标题补全。
	if len(detail.ActionItems) != 3 {
		t.Fatalf("actionItems len = %d, want 3: %+v", len(detail.ActionItems), detail.ActionItems)
	}
	if detail.ActionItems[0].Title != "任务A" || detail.ActionItems[0].AssigneeAgentID != f.pm.ID ||
		detail.ActionItems[0].Priority != store.PriorityHigh || detail.ActionItems[0].Status != store.ActionItemStatusPendingConfirm ||
		detail.ActionItems[0].MeetingID != meeting.ID || detail.ActionItems[0].ID == "" {
		t.Errorf("actionItems[0] mismatch: %+v", detail.ActionItems[0])
	}
	if detail.ActionItems[1].Title != "任务B" || detail.ActionItems[1].AssigneeAgentID != "" ||
		detail.ActionItems[1].Priority != store.PriorityMedium || detail.ActionItems[1].Status != store.ActionItemStatusPendingConfirm {
		t.Errorf("actionItems[1] mismatch: %+v", detail.ActionItems[1])
	}
	if detail.ActionItems[2].Title != "待办事项" || detail.ActionItems[2].AssigneeAgentID != "" ||
		detail.ActionItems[2].Priority != store.PriorityLow || detail.ActionItems[2].Status != store.ActionItemStatusPendingConfirm {
		t.Errorf("actionItems[2] mismatch: %+v", detail.ActionItems[2])
	}

	// 请求 hints 校验。
	summaryReqs := fake.requestsByKind(llm.KindSummary, false)
	if len(summaryReqs) != 1 {
		t.Fatalf("summary requests = %d, want 1", len(summaryReqs))
	}
	ids := summaryReqs[0].Hints.ParticipantIDs
	if len(ids) != 3 || ids[0] != f.pm.ID || ids[1] != f.dev.ID || ids[2] != f.host.ID {
		t.Errorf("summary ParticipantIDs = %v", ids)
	}
	checks := summaryReqs[0].Hints.CompletionCheckItems
	if len(checks) != 3 || checks[0] != "目标与范围明确" {
		t.Errorf("summary CompletionCheckItems = %v", checks)
	}
	speechReqs := fake.requestsByKind(llm.KindSpeech, true)
	if len(speechReqs) != 12 {
		t.Errorf("speech requests = %d, want 12", len(speechReqs))
	}
	for _, req := range speechReqs {
		if req.Hints.Topic != meeting.Topic || req.Hints.PhaseKey == "" || req.Hints.PhaseName == "" ||
			req.Hints.AgentName == "" || req.Hints.AgentRole == "" {
			t.Errorf("speech hints incomplete: %+v", req.Hints)
		}
	}
}

func TestMeetingEnginePhaseRoundsTwo(t *testing.T) {
	f := newEngineFixture(t)
	participants := []store.MeetingParticipant{
		f.participant(f.pm, "产品经理", 0),
		f.participant(f.dev, "研发负责人", 1),
	}
	meeting := f.createMeeting("Q1 版本上线计划", store.ProtocolPlanning, 2, "", participants)
	_, detail := f.startAndAwait(t, newDefaultEngineFake(f.pm.ID), nil, meeting)

	if len(detail.Messages) != 4*2*2 {
		t.Fatalf("messages len = %d, want 16", len(detail.Messages))
	}
	for pi := range detail.Phases {
		for round := 1; round <= 2; round++ {
			base := pi*4 + (round-1)*2
			first, second := detail.Messages[base], detail.Messages[base+1]
			if first.Round != round || second.Round != round {
				t.Errorf("phase %d round %d message rounds = %d/%d", pi, round, first.Round, second.Round)
			}
			if first.SenderName != "产品经理" || second.SenderName != "研发负责人" {
				t.Errorf("phase %d round %d order = %q/%q", pi, round, first.SenderName, second.SenderName)
			}
			if first.PhaseIndex != pi || second.PhaseIndex != pi {
				t.Errorf("phase %d round %d phaseIndex mismatch", pi, round)
			}
		}
	}
}

func TestMeetingEngineSpeechFailureRetryAndSystemMessage(t *testing.T) {
	f := newEngineFixture(t)
	participants := []store.MeetingParticipant{
		f.participant(f.pm, "产品经理", 0),
		f.participant(f.dev, "研发负责人", 1),
	}
	meeting := f.createMeeting("Q1 版本上线计划", store.ProtocolPlanning, 1, "", participants)
	fake := newDefaultEngineFake(f.pm.ID)
	var streamCalls atomic.Int32
	fake.SetStreamFn(func(ctx context.Context, req llm.ChatRequest, onDelta func(string) error) (string, error) {
		idx := streamCalls.Add(1)
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if req.Hints.AgentName == "研发负责人" {
			return "", errors.New("dev unavailable")
		}
		if idx == 1 {
			return "", errors.New("temporary failure")
		}
		return defaultSpeechStream(ctx, req, onDelta)
	})

	_, detail := f.startAndAwait(t, fake, nil, meeting)

	// pm: frame 2 次(失败+重试成功) + 其他 3 阶段各 1 次 = 5；dev: 每阶段 2 次 × 4 = 8；合计 13。
	if got := streamCalls.Load(); got != 13 {
		t.Errorf("stream calls = %d, want 13 (retry once per failure)", got)
	}
	if len(detail.Messages) != 4*2 {
		t.Fatalf("messages len = %d, want 8: %+v", len(detail.Messages), detail.Messages)
	}
	systemCount := 0
	for _, msg := range detail.Messages {
		if msg.SenderType == store.SenderTypeSystem {
			systemCount++
			if msg.SenderName != "系统" || msg.Role != "system" || msg.SenderAgentID != "" {
				t.Errorf("system message meta mismatch: %+v", msg)
			}
			if !strings.Contains(msg.Content, "[发言失败: 研发负责人:") || !strings.Contains(msg.Content, "dev unavailable") {
				t.Errorf("system message content mismatch: %q", msg.Content)
			}
		}
	}
	if systemCount != 4 {
		t.Errorf("system messages = %d, want 4", systemCount)
	}
	if !strings.Contains(detail.Messages[0].Content, "产品经理") {
		t.Errorf("first message should be pm speech after retry: %+v", detail.Messages[0])
	}
	for _, ph := range detail.Phases {
		if ph.Status != store.PhaseStatusDone || ph.Artifact == nil || ph.Artifact.Error != "" {
			t.Errorf("phase should still complete: %+v", ph)
		}
	}
}

func TestMeetingEnginePhaseArtifactFailure(t *testing.T) {
	t.Run("retry_then_success", func(t *testing.T) {
		f := newEngineFixture(t)
		participants := []store.MeetingParticipant{f.participant(f.pm, "产品经理", 0)}
		meeting := f.createMeeting("Q1 版本上线计划", store.ProtocolPlanning, 1, "", participants)
		fake := newEngineFake()
		var artifactCalls atomic.Int32
		fake.SetChatFn(func(ctx context.Context, req llm.ChatRequest) (string, error) {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			switch req.Kind {
			case llm.KindPhaseArtifact:
				if artifactCalls.Add(1) == 1 {
					return "not-json", nil
				}
				return defaultArtifactJSON(req.Hints.PhaseKey), nil
			case llm.KindSummary:
				return defaultSummaryJSON(f.pm.ID, req.Hints.CompletionCheckItems), nil
			default:
				return "", fmt.Errorf("unexpected kind %q", req.Kind)
			}
		})
		_, detail := f.startAndAwait(t, fake, nil, meeting)
		if got := artifactCalls.Load(); got != 5 {
			t.Errorf("artifact calls = %d, want 5 (1 failed + 4 success)", got)
		}
		for _, ph := range detail.Phases {
			if ph.Status != store.PhaseStatusDone || ph.Artifact == nil || ph.Artifact.Error != "" || ph.Artifact.Summary == "" {
				t.Errorf("phase artifact mismatch: %+v", ph)
			}
		}
	})

	t.Run("persistent_failure_writes_empty_artifact", func(t *testing.T) {
		f := newEngineFixture(t)
		participants := []store.MeetingParticipant{f.participant(f.pm, "产品经理", 0)}
		meeting := f.createMeeting("Q1 版本上线计划", store.ProtocolPlanning, 1, "", participants)
		fake := newEngineFake()
		var artifactCalls atomic.Int32
		fake.SetChatFn(func(ctx context.Context, req llm.ChatRequest) (string, error) {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			switch req.Kind {
			case llm.KindPhaseArtifact:
				artifactCalls.Add(1)
				return "still not json", nil
			case llm.KindSummary:
				return defaultSummaryJSON(f.pm.ID, req.Hints.CompletionCheckItems), nil
			default:
				return "", fmt.Errorf("unexpected kind %q", req.Kind)
			}
		})
		_, detail := f.startAndAwait(t, fake, nil, meeting)
		if got := artifactCalls.Load(); got != 8 {
			t.Errorf("artifact calls = %d, want 8 (2 attempts × 4 phases)", got)
		}
		for _, ph := range detail.Phases {
			if ph.Status != store.PhaseStatusDone {
				t.Errorf("phase status = %q, want DONE", ph.Status)
			}
			if ph.Artifact == nil || ph.Artifact.Error == "" || ph.Artifact.Summary != "" {
				t.Errorf("phase artifact should be empty with error: %+v", ph.Artifact)
			}
			if ph.Artifact != nil && (ph.Artifact.KeyFindings == nil || ph.Artifact.Decisions == nil || ph.Artifact.UnresolvedIssues == nil) {
				t.Errorf("empty artifact slices should be non-nil: %+v", ph.Artifact)
			}
		}
		if detail.Summary == "" || len(detail.ActionItems) != 3 {
			t.Errorf("meeting should still summarize: summary=%q actionItems=%d", detail.Summary, len(detail.ActionItems))
		}
	})
}

func TestMeetingEngineSummaryFailureAndRetry(t *testing.T) {
	f := newEngineFixture(t)
	participants := []store.MeetingParticipant{
		f.participant(f.pm, "产品经理", 0),
		f.participant(f.dev, "研发负责人", 1),
	}
	meeting := f.createMeeting("Q1 版本上线计划", store.ProtocolPlanning, 1, "", participants)
	fake := newEngineFake()
	var failSummary atomic.Bool
	failSummary.Store(true)
	fake.SetChatFn(func(ctx context.Context, req llm.ChatRequest) (string, error) {
		switch req.Kind {
		case llm.KindPhaseArtifact:
			return defaultArtifactJSON(req.Hints.PhaseKey), nil
		case llm.KindSummary:
			if failSummary.Load() {
				return "invalid summary", nil
			}
			return defaultSummaryJSON(f.pm.ID, req.Hints.CompletionCheckItems), nil
		default:
			return "", fmt.Errorf("unexpected kind %q", req.Kind)
		}
	})
	hub := ws.NewHub()
	engine := NewMeetingEngine(f.st, fake, hub, 40, nil, nil)
	col := subscribeHub(t, hub, meeting.ID)

	if err := engine.Start(context.Background(), meeting.ID); err != nil {
		t.Fatalf("Start: %v", err)
	}
	failed := waitForStatus(t, f.st, meeting.ID, store.MeetingStatusFailed, 5*time.Second)
	if failed.EndedAt == nil || failed.Summary != "" {
		t.Errorf("failed meeting fields mismatch: ended=%v summary=%q", failed.EndedAt, failed.Summary)
	}
	if len(failed.Messages) != 8 {
		t.Errorf("messages should be preserved on failure, got %d", len(failed.Messages))
	}
	for _, ph := range failed.Phases {
		if ph.Status != store.PhaseStatusDone || ph.Artifact == nil {
			t.Errorf("phase should be preserved on summary failure: %+v", ph)
		}
	}
	if len(failed.ActionItems) != 0 {
		t.Errorf("failed summary should not create action items: %d", len(failed.ActionItems))
	}
	waitForEvent(t, col, "error event on summary failure", func(ev map[string]any) bool {
		return ev["type"] == protocol.TypeError
	}, 2*time.Second)
	waitForEvent(t, col, "meeting.status FAILED", func(ev map[string]any) bool {
		return ev["type"] == protocol.TypeMeetingStatus && ev["status"] == store.MeetingStatusFailed
	}, 2*time.Second)
	if reqs := fake.requestsByKind(llm.KindSummary, false); len(reqs) != 2 {
		t.Errorf("summary attempts = %d, want 2 (initial + 1 retry)", len(reqs))
	}

	// 重试总结成功。
	failSummary.Store(false)
	if err := engine.RetrySummary(context.Background(), meeting.ID); err != nil {
		t.Fatalf("RetrySummary: %v", err)
	}
	detail := waitForStatus(t, f.st, meeting.ID, store.MeetingStatusAwaitingConfirmation, 5*time.Second)
	if detail.Summary != "会议总结：达成共识" || len(detail.ActionItems) != 3 || len(detail.Messages) != 8 {
		t.Errorf("retry summary result mismatch: summary=%q items=%d messages=%d", detail.Summary, len(detail.ActionItems), len(detail.Messages))
	}

	// 非 FAILED 状态重试总结报错。
	if err := engine.RetrySummary(context.Background(), meeting.ID); err == nil || !strings.Contains(err.Error(), "状态") {
		t.Errorf("RetrySummary on AWAITING error = %v, want status error", err)
	}
}

func TestMeetingEngineStopMidRun(t *testing.T) {
	t.Run("current_phase_has_messages_done", func(t *testing.T) {
		f := newEngineFixture(t)
		participants := []store.MeetingParticipant{
			f.participant(f.pm, "产品经理", 0),
			f.participant(f.dev, "研发负责人", 1),
		}
		meeting := f.createMeeting("Q1 版本上线计划", store.ProtocolPlanning, 1, "", participants)
		fake := newDefaultEngineFake(f.pm.ID)
		enteredDev := make(chan struct{})
		var once sync.Once
		var devCalls atomic.Int32
		fake.SetStreamFn(func(ctx context.Context, req llm.ChatRequest, onDelta func(string) error) (string, error) {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			if req.Hints.AgentName == "研发负责人" {
				if devCalls.Add(1) == 1 {
					once.Do(func() { close(enteredDev) })
					<-ctx.Done()
					return "", ctx.Err()
				}
				return "", ctx.Err()
			}
			return defaultSpeechStream(ctx, req, onDelta)
		})
		engine := NewMeetingEngine(f.st, fake, nil, 40, nil, nil)
		if err := engine.Start(context.Background(), meeting.ID); err != nil {
			t.Fatalf("Start: %v", err)
		}
		select {
		case <-enteredDev:
		case <-time.After(3 * time.Second):
			t.Fatal("dev speech never started")
		}
		start := time.Now()
		if err := engine.Stop(context.Background(), meeting.ID); err != nil {
			t.Fatalf("Stop: %v", err)
		}
		if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
			t.Errorf("Stop should return immediately, took %v", elapsed)
		}

		detail := waitForStatus(t, f.st, meeting.ID, store.MeetingStatusAwaitingConfirmation, 5*time.Second)
		if detail.Phases[0].Status != store.PhaseStatusDone || detail.Phases[0].Artifact == nil || detail.Phases[0].Artifact.Summary == "" {
			t.Errorf("current phase should be DONE with artifact after stop: %+v", detail.Phases[0])
		}
		for i := 1; i < len(detail.Phases); i++ {
			if detail.Phases[i].Status != store.PhaseStatusSkipped {
				t.Errorf("phase[%d] status = %q, want SKIPPED", i, detail.Phases[i].Status)
			}
		}
		if len(detail.Messages) != 1 || detail.Messages[0].SenderName != "产品经理" {
			t.Errorf("only the completed speech should be stored (no failure system message): %+v", detail.Messages)
		}
		if detail.Summary == "" || len(detail.ActionItems) != 3 {
			t.Errorf("stop should still summarize: summary=%q items=%d", detail.Summary, len(detail.ActionItems))
		}
	})

	t.Run("no_messages_current_phase_skipped", func(t *testing.T) {
		f := newEngineFixture(t)
		participants := []store.MeetingParticipant{f.participant(f.pm, "产品经理", 0)}
		meeting := f.createMeeting("Q1 版本上线计划", store.ProtocolPlanning, 1, "", participants)
		fake := newDefaultEngineFake(f.pm.ID)
		entered := make(chan struct{})
		var once sync.Once
		fake.SetStreamFn(func(ctx context.Context, req llm.ChatRequest, onDelta func(string) error) (string, error) {
			once.Do(func() { close(entered) })
			<-ctx.Done()
			return "", ctx.Err()
		})
		engine := NewMeetingEngine(f.st, fake, nil, 40, nil, nil)
		if err := engine.Start(context.Background(), meeting.ID); err != nil {
			t.Fatalf("Start: %v", err)
		}
		select {
		case <-entered:
		case <-time.After(3 * time.Second):
			t.Fatal("speech never started")
		}
		if err := engine.Stop(context.Background(), meeting.ID); err != nil {
			t.Fatalf("Stop: %v", err)
		}
		detail := waitForStatus(t, f.st, meeting.ID, store.MeetingStatusAwaitingConfirmation, 5*time.Second)
		for i, ph := range detail.Phases {
			if ph.Status != store.PhaseStatusSkipped {
				t.Errorf("phase[%d] status = %q, want SKIPPED", i, ph.Status)
			}
		}
		if len(detail.Messages) != 0 {
			t.Errorf("messages should be empty, got %d", len(detail.Messages))
		}
		if detail.Summary == "" || len(detail.ActionItems) != 3 {
			t.Errorf("stop should still summarize: summary=%q items=%d", detail.Summary, len(detail.ActionItems))
		}
		if reqs := fake.requestsByKind(llm.KindPhaseArtifact, false); len(reqs) != 0 {
			t.Errorf("no phase artifact should be synthesized when no messages, got %d calls", len(reqs))
		}
	})
}

func TestMeetingEngineStopValidation(t *testing.T) {
	f := newEngineFixture(t)
	engine := NewMeetingEngine(f.st, newDefaultEngineFake(f.pm.ID), nil, 40, nil, nil)
	ctx := context.Background()

	if err := engine.Stop(ctx, "missing-id"); err == nil || !strings.Contains(err.Error(), "不存在") {
		t.Errorf("Stop missing error = %v, want 不存在", err)
	}
	meeting := f.createMeeting("Q1 版本上线计划", store.ProtocolPlanning, 1, "", []store.MeetingParticipant{f.participant(f.pm, "产品经理", 0)})
	if err := engine.Stop(ctx, meeting.ID); err == nil || (!strings.Contains(err.Error(), "状态") && !strings.Contains(err.Error(), "无法")) {
		t.Errorf("Stop DRAFT error = %v, want status error", err)
	}
}

func TestMeetingEngineConfirm(t *testing.T) {
	f := newEngineFixture(t)
	participants := []store.MeetingParticipant{
		f.participant(f.pm, "产品经理", 0),
		f.participant(f.dev, "研发负责人", 1),
	}
	meeting := f.createMeeting("Q1 版本上线计划", store.ProtocolPlanning, 1, "", participants)
	sink := &recordingSink{}
	engine, detail := f.startAndAwait(t, newDefaultEngineFake(f.pm.ID), sink, meeting)
	ctx := context.Background()
	if len(detail.ActionItems) != 3 {
		t.Fatalf("actionItems len = %d, want 3", len(detail.ActionItems))
	}
	itemA, itemB, itemC := detail.ActionItems[0], detail.ActionItems[1], detail.ActionItems[2]

	// 非法请求：未知 ID / 空 ID / 非法负责人 / 非法优先级，均不得改变状态或调用 sink。
	badPayloads := []ConfirmPayload{
		{ActionItems: &[]ConfirmActionItem{{ID: "ghost", Title: "x", Priority: "high"}}},
		{ActionItems: &[]ConfirmActionItem{{ID: "  ", Title: "x", Priority: "high"}}},
		{ActionItems: &[]ConfirmActionItem{{ID: itemA.ID, Title: "x", AssigneeAgentID: "ghost-agent", Priority: "high"}}},
		{ActionItems: &[]ConfirmActionItem{{ID: itemA.ID, Title: "x", AssigneeAgentID: f.pm.ID, Priority: "urgent"}}},
	}
	for i, p := range badPayloads {
		err := engine.Confirm(ctx, meeting.ID, p)
		if err == nil {
			t.Fatalf("bad payload[%d] should fail", i)
		}
		if !strings.Contains(err.Error(), "参数") && !strings.Contains(err.Error(), "无效") && !strings.Contains(err.Error(), "必须") {
			t.Errorf("bad payload[%d] error should be parameter error: %v", i, err)
		}
	}
	still, err := f.st.GetMeetingDetail(ctx, meeting.ID)
	if err != nil {
		t.Fatalf("GetMeetingDetail: %v", err)
	}
	if still.Status != store.MeetingStatusAwaitingConfirmation || len(still.ActionItems) != 3 || len(sink.snapshot()) != 0 {
		t.Errorf("failed confirm should not mutate: status=%q items=%d published=%d", still.Status, len(still.ActionItems), len(sink.snapshot()))
	}

	newTitle := "改后标题"
	newSummary := "人工修改后的总结"
	newPoints := []string{"人工要点1", "人工要点2"}
	newDecisions := []string{"人工决议"}
	issues := []store.UnresolvedIssue{
		{Text: "人工未决一", PhaseKey: "challenge"},
		{ID: "keep", Text: "人工未决一", PhaseKey: "challenge", Status: store.UnresolvedIssueStatusResolved},
		{ID: "u2", Text: "人工未决二", PhaseKey: "final", Status: store.UnresolvedIssueStatusResolved},
	}
	payload := ConfirmPayload{
		Summary:          &newSummary,
		KeyPoints:        &newPoints,
		Decisions:        &newDecisions,
		UnresolvedIssues: &issues,
		ActionItems: &[]ConfirmActionItem{
			{ID: itemB.ID, Title: itemB.Title, Description: itemB.Description, AssigneeAgentID: itemB.AssigneeAgentID, Priority: itemB.Priority},
			{ID: itemA.ID, Title: newTitle, Description: "新描述", AssigneeAgentID: f.dev.ID, Priority: "low"},
		},
	}
	if err := engine.Confirm(ctx, meeting.ID, payload); err != nil {
		t.Fatalf("Confirm: %v", err)
	}

	confirmed, err := f.st.GetMeetingDetail(ctx, meeting.ID)
	if err != nil {
		t.Fatalf("GetMeetingDetail: %v", err)
	}
	if confirmed.Status != store.MeetingStatusConfirmed || confirmed.EndedAt == nil {
		t.Errorf("status/endedAt mismatch: status=%q ended=%v", confirmed.Status, confirmed.EndedAt)
	}
	if confirmed.Summary != newSummary || len(confirmed.KeyPoints) != 2 || len(confirmed.Decisions) != 1 {
		t.Errorf("summary edits not applied: %+v", confirmed.Meeting)
	}
	if len(confirmed.UnresolvedIssues) != 2 {
		t.Fatalf("unresolvedIssues len = %d, want 2: %+v", len(confirmed.UnresolvedIssues), confirmed.UnresolvedIssues)
	}
	if confirmed.UnresolvedIssues[0].ID == "" || confirmed.UnresolvedIssues[0].Status != store.UnresolvedIssueStatusOpen || confirmed.UnresolvedIssues[0].Text != "人工未决一" {
		t.Errorf("unresolved[0] mismatch: %+v", confirmed.UnresolvedIssues[0])
	}
	if confirmed.UnresolvedIssues[1].ID != "u2" || confirmed.UnresolvedIssues[1].Status != store.UnresolvedIssueStatusResolved {
		t.Errorf("unresolved[1] mismatch: %+v", confirmed.UnresolvedIssues[1])
	}
	if len(confirmed.ActionItems) != 2 {
		t.Fatalf("confirmed actionItems len = %d, want 2 (itemC deleted): %+v", len(confirmed.ActionItems), confirmed.ActionItems)
	}
	byID := make(map[string]store.ActionItem, len(confirmed.ActionItems))
	for _, it := range confirmed.ActionItems {
		byID[it.ID] = it
	}
	if _, exists := byID[itemC.ID]; exists {
		t.Errorf("itemC should be deleted")
	}
	gotB, okB := byID[itemB.ID]
	if !okB || gotB.Status != store.ActionItemStatusOpen {
		t.Errorf("retained itemB mismatch: %+v", gotB)
	}
	gotA, okA := byID[itemA.ID]
	if !okA || gotA.Title != newTitle || gotA.Description != "新描述" ||
		gotA.AssigneeAgentID != f.dev.ID || gotA.Priority != store.PriorityLow || gotA.Status != store.ActionItemStatusOpen {
		t.Errorf("updated itemA mismatch: %+v", gotA)
	}

	published := sink.snapshot()
	if len(published) != 1 || len(published[0]) != 2 {
		t.Fatalf("sink published = %+v, want 1 batch of 2 items", published)
	}
	for _, it := range published[0] {
		if it.Status != store.ActionItemStatusOpen {
			t.Errorf("published item should be OPEN: %+v", it)
		}
	}

	// 已确认会议不可重复确认。
	if err := engine.Confirm(ctx, meeting.ID, ConfirmPayload{}); err == nil || !strings.Contains(err.Error(), "状态") && !strings.Contains(err.Error(), "尚未") {
		t.Errorf("confirm on CONFIRMED error = %v", err)
	}

	t.Run("nil_action_items_keep_all_open", func(t *testing.T) {
		f2 := newEngineFixture(t)
		ps := []store.MeetingParticipant{f2.participant(f2.pm, "产品经理", 0)}
		m2 := f2.createMeeting("Q1 版本上线计划", store.ProtocolPlanning, 1, "", ps)
		sink2 := &recordingSink{}
		e2, d2 := f2.startAndAwait(t, newDefaultEngineFake(f2.pm.ID), sink2, m2)
		if len(d2.ActionItems) != 3 {
			t.Fatalf("actionItems len = %d, want 3", len(d2.ActionItems))
		}
		if err := e2.Confirm(ctx, m2.ID, ConfirmPayload{}); err != nil {
			t.Fatalf("Confirm nil action items: %v", err)
		}
		got, err := f2.st.GetMeetingDetail(ctx, m2.ID)
		if err != nil {
			t.Fatalf("GetMeetingDetail: %v", err)
		}
		if got.Status != store.MeetingStatusConfirmed || len(got.ActionItems) != 3 {
			t.Errorf("nil actionItems should keep all: status=%q items=%d", got.Status, len(got.ActionItems))
		}
		for _, it := range got.ActionItems {
			if it.Status != store.ActionItemStatusOpen {
				t.Errorf("item should become OPEN: %+v", it)
			}
		}
		pub := sink2.snapshot()
		if len(pub) != 1 || len(pub[0]) != 3 {
			t.Errorf("sink should publish 3 items: %+v", pub)
		}
	})
}

func TestMeetingEngineRecoverInterrupted(t *testing.T) {
	f := newEngineFixture(t)
	ctx := context.Background()
	ps := []store.MeetingParticipant{f.participant(f.pm, "产品经理", 0)}
	running := f.createMeeting("运行中会议", store.ProtocolPlanning, 1, "", ps)
	summarizing := f.createMeeting("总结中会议", store.ProtocolPlanning, 1, "", ps)
	draft := f.createMeeting("草稿会议", store.ProtocolPlanning, 1, "", ps)

	// running 会议：frame DONE 有产物、propose RUNNING、有消息。
	m, err := f.st.GetMeeting(ctx, running.ID)
	if err != nil {
		t.Fatalf("GetMeeting: %v", err)
	}
	m.Status = store.MeetingStatusRunning
	m.CurrentPhaseKey = "propose"
	if err := f.st.UpdateMeeting(ctx, m); err != nil {
		t.Fatalf("UpdateMeeting: %v", err)
	}
	phases, err := f.st.ListMeetingPhases(ctx, running.ID)
	if err != nil {
		t.Fatalf("ListMeetingPhases: %v", err)
	}
	now := time.Now().UTC()
	phases[0].Status = store.PhaseStatusDone
	phases[0].Artifact = &store.PhaseArtifact{
		Summary: "已完成产物", KeyFindings: []string{"发现"}, Decisions: []string{}, UnresolvedIssues: []string{},
	}
	if err := f.st.UpdateMeetingPhase(ctx, &phases[0]); err != nil {
		t.Fatalf("UpdateMeetingPhase frame: %v", err)
	}
	phases[1].Status = store.PhaseStatusRunning
	phases[1].StartedAt = &now
	if err := f.st.UpdateMeetingPhase(ctx, &phases[1]); err != nil {
		t.Fatalf("UpdateMeetingPhase propose: %v", err)
	}
	if err := f.st.AddMessage(ctx, &store.Message{
		MeetingID: running.ID, PhaseKey: "propose", PhaseIndex: 1, Round: 1,
		SenderType: store.SenderTypeAgent, SenderName: "产品经理", Role: "产品经理", Content: "进行中的发言",
	}); err != nil {
		t.Fatalf("AddMessage: %v", err)
	}

	// summarizing 会议：4 阶段 DONE，状态 SUMMARIZING。
	ms, err := f.st.GetMeeting(ctx, summarizing.ID)
	if err != nil {
		t.Fatalf("GetMeeting summarizing: %v", err)
	}
	ms.Status = store.MeetingStatusSummarizing
	if err := f.st.UpdateMeeting(ctx, ms); err != nil {
		t.Fatalf("UpdateMeeting summarizing: %v", err)
	}
	phases2, err := f.st.ListMeetingPhases(ctx, summarizing.ID)
	if err != nil {
		t.Fatalf("ListMeetingPhases summarizing: %v", err)
	}
	for i := range phases2 {
		phases2[i].Status = store.PhaseStatusDone
		if err := f.st.UpdateMeetingPhase(ctx, &phases2[i]); err != nil {
			t.Fatalf("UpdateMeetingPhase summarizing: %v", err)
		}
	}

	engine := NewMeetingEngine(f.st, newDefaultEngineFake(f.pm.ID), nil, 40, nil, nil)
	if err := engine.RecoverInterrupted(ctx); err != nil {
		t.Fatalf("RecoverInterrupted: %v", err)
	}

	gotRunning, err := f.st.GetMeetingDetail(ctx, running.ID)
	if err != nil {
		t.Fatalf("GetMeetingDetail running: %v", err)
	}
	if gotRunning.Status != store.MeetingStatusFailed {
		t.Errorf("running meeting status = %q, want FAILED", gotRunning.Status)
	}
	if len(gotRunning.Messages) != 1 {
		t.Errorf("messages should be preserved, got %d", len(gotRunning.Messages))
	}
	if gotRunning.Phases[0].Status != store.PhaseStatusDone || gotRunning.Phases[0].Artifact == nil || gotRunning.Phases[0].Artifact.Summary != "已完成产物" {
		t.Errorf("done phase/artifact should be preserved: %+v", gotRunning.Phases[0])
	}
	if gotRunning.Phases[1].Status != store.PhaseStatusSkipped {
		t.Errorf("running phase status = %q, want SKIPPED", gotRunning.Phases[1].Status)
	}
	if gotRunning.Phases[2].Status != store.PhaseStatusPending || gotRunning.Phases[3].Status != store.PhaseStatusPending {
		t.Errorf("pending phases should remain PENDING: %+v %+v", gotRunning.Phases[2], gotRunning.Phases[3])
	}

	gotSumm, err := f.st.GetMeeting(ctx, summarizing.ID)
	if err != nil {
		t.Fatalf("GetMeeting summarizing: %v", err)
	}
	if gotSumm.Status != store.MeetingStatusFailed {
		t.Errorf("summarizing meeting status = %q, want FAILED", gotSumm.Status)
	}
	gotDraft, err := f.st.GetMeeting(ctx, draft.ID)
	if err != nil {
		t.Fatalf("GetMeeting draft: %v", err)
	}
	if gotDraft.Status != store.MeetingStatusDraft {
		t.Errorf("draft meeting status = %q, want DRAFT", gotDraft.Status)
	}
}

func TestMeetingEngineAutoRoleParticipants(t *testing.T) {
	f := newEngineFixture(t)
	participants := []store.MeetingParticipant{
		{AgentID: "", Name: "产品经理", Role: "产品经理", Responsibilities: "需求", SystemPrompt: "你是产品", SpeakOrder: 0, RoleSource: store.RoleSourceGenerated},
		{AgentID: "", Name: "技术负责人", Role: "技术负责人", Responsibilities: "技术", SystemPrompt: "你是技术", SpeakOrder: 1, RoleSource: store.RoleSourceGenerated},
	}
	meeting := f.createMeeting("线上支付故障排查", store.ProtocolProblemSolving, 1, "", participants)
	_, detail := f.startAndAwait(t, newDefaultEngineFake(""), nil, meeting)

	if len(detail.Phases) != 4 || len(detail.Messages) != 8 {
		t.Fatalf("auto role flow mismatch: phases=%d messages=%d", len(detail.Phases), len(detail.Messages))
	}
	for _, ph := range detail.Phases {
		if ph.Status != store.PhaseStatusDone || ph.Artifact == nil {
			t.Errorf("auto role phase mismatch: %+v", ph)
		}
	}
	for _, msg := range detail.Messages {
		if msg.SenderAgentID != "" {
			t.Errorf("generated participant message senderAgentId should be empty: %+v", msg)
		}
	}
	if len(detail.CompletionCheck) != 3 || detail.CompletionCheck[0].Item != "根因假设有证据支撑" {
		t.Errorf("completionCheck should follow problem_solving template: %+v", detail.CompletionCheck)
	}
	if len(detail.ActionItems) != 3 {
		t.Fatalf("actionItems len = %d, want 3", len(detail.ActionItems))
	}
	for _, it := range detail.ActionItems {
		if it.AssigneeAgentID != "" {
			t.Errorf("auto role action item assignee should be empty: %+v", it)
		}
	}
}

func TestMeetingEngineStartAndStateValidation(t *testing.T) {
	f := newEngineFixture(t)
	ctx := context.Background()

	if err := NewMeetingEngine(f.st, newDefaultEngineFake(f.pm.ID), nil, 40, nil, nil).Start(ctx, "missing"); err == nil || !strings.Contains(err.Error(), "不存在") {
		t.Errorf("Start missing error = %v, want 不存在", err)
	}
	emptyTopic := f.createMeeting("  ", store.ProtocolPlanning, 1, "", []store.MeetingParticipant{f.participant(f.pm, "产品经理", 0)})
	engine := NewMeetingEngine(f.st, newDefaultEngineFake(f.pm.ID), nil, 40, nil, nil)
	if err := engine.Start(ctx, emptyTopic.ID); err == nil || !strings.Contains(err.Error(), "议题") {
		t.Errorf("Start empty topic error = %v, want 议题", err)
	}
	noParticipants := f.createMeeting("无参与人会议", store.ProtocolPlanning, 1, "", nil)
	if err := engine.Start(ctx, noParticipants.ID); err == nil || !strings.Contains(err.Error(), "参与人") {
		t.Errorf("Start no participants error = %v, want 参与人", err)
	}
	if err := engine.Confirm(ctx, emptyTopic.ID, ConfirmPayload{}); err == nil || (!strings.Contains(err.Error(), "状态") && !strings.Contains(err.Error(), "尚未")) {
		t.Errorf("Confirm non-awaiting error = %v, want status error", err)
	}
	if err := engine.Confirm(ctx, "missing", ConfirmPayload{}); err == nil || !strings.Contains(err.Error(), "不存在") {
		t.Errorf("Confirm missing error = %v, want 不存在", err)
	}
	if err := engine.RetrySummary(ctx, emptyTopic.ID); err == nil || !strings.Contains(err.Error(), "状态") {
		t.Errorf("RetrySummary non-failed error = %v, want status error", err)
	}
	if err := engine.RetrySummary(ctx, "missing"); err == nil || !strings.Contains(err.Error(), "不存在") {
		t.Errorf("RetrySummary missing error = %v, want 不存在", err)
	}

	// 重复 Start 防护。
	meeting := f.createMeeting("Q1 版本上线计划", store.ProtocolPlanning, 1, "", []store.MeetingParticipant{f.participant(f.pm, "产品经理", 0)})
	fake := newDefaultEngineFake(f.pm.ID)
	entered := make(chan struct{})
	var once sync.Once
	fake.SetStreamFn(func(ctx context.Context, req llm.ChatRequest, onDelta func(string) error) (string, error) {
		once.Do(func() { close(entered) })
		<-ctx.Done()
		return "", ctx.Err()
	})
	engine2 := NewMeetingEngine(f.st, fake, nil, 40, nil, nil)
	if err := engine2.Start(ctx, meeting.ID); err != nil {
		t.Fatalf("Start: %v", err)
	}
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("speech never started")
	}
	if err := engine2.Start(ctx, meeting.ID); err == nil || (!strings.Contains(err.Error(), "状态") && !strings.Contains(err.Error(), "重复") && !strings.Contains(err.Error(), "运行")) {
		t.Errorf("duplicate Start error = %v, want state/running error", err)
	}
	if err := engine2.Stop(ctx, meeting.ID); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	waitForStatus(t, f.st, meeting.ID, store.MeetingStatusAwaitingConfirmation, 5*time.Second)
	if err := engine2.Start(ctx, meeting.ID); err == nil || !strings.Contains(err.Error(), "状态") {
		t.Errorf("Start on AWAITING error = %v, want status error", err)
	}
	if err := engine2.Stop(ctx, meeting.ID); err == nil || (!strings.Contains(err.Error(), "状态") && !strings.Contains(err.Error(), "无法")) {
		t.Errorf("Stop on AWAITING error = %v, want status error", err)
	}
}

func TestSpeakingOrder(t *testing.T) {
	ps := []store.MeetingParticipant{
		{AgentID: "h", Name: "主持", SpeakOrder: 0},
		{AgentID: "a", Name: "A", SpeakOrder: 1},
		{AgentID: "b", Name: "B", SpeakOrder: 2},
	}
	ordered := speakingOrder(ps, "h")
	want := []string{"a", "b", "h"}
	for i, id := range want {
		if ordered[i].AgentID != id {
			t.Errorf("host last order[%d] = %q, want %q", i, ordered[i].AgentID, id)
		}
	}
	if ps[0].AgentID != "h" {
		t.Error("speakingOrder must not mutate input slice")
	}
	noHost := speakingOrder(ps, "")
	if noHost[0].AgentID != "h" || noHost[1].AgentID != "a" || noHost[2].AgentID != "b" {
		t.Errorf("no host order mismatch: %+v", noHost)
	}
	unknownHost := speakingOrder(ps, "zzz")
	if unknownHost[0].AgentID != "h" {
		t.Errorf("unknown host should keep order: %+v", unknownHost)
	}
}

// ---- P9 会议工具调用测试辅助 ----

type testToolPlugin struct {
	toolType string

	mu          sync.Mutex
	caps        []tools.Capability
	invocations []tools.Invocation
	invokeHook  func(ctx context.Context, spec tools.AgentSpec, inv tools.Invocation) (tools.Result, error)
}

func newTestToolPlugin(toolType string, caps ...tools.Capability) *testToolPlugin {
	return &testToolPlugin{toolType: toolType, caps: caps}
}

func (p *testToolPlugin) Descriptor() tools.Descriptor {
	return tools.Descriptor{
		Type:         p.toolType,
		Label:        "测试工具插件",
		Description:  "用于会议引擎测试的插件",
		Builtin:      false,
		Capabilities: p.caps,
	}
}

func (p *testToolPlugin) ValidateConfig(raw json.RawMessage) (json.RawMessage, error) {
	if len(raw) == 0 {
		return json.RawMessage("{}"), nil
	}
	return raw, nil
}

func (p *testToolPlugin) Build(spec tools.AgentSpec) (tools.Tool, error) {
	return &testToolInstance{plugin: p, spec: spec}, nil
}

func (p *testToolPlugin) setInvokeHook(fn func(ctx context.Context, spec tools.AgentSpec, inv tools.Invocation) (tools.Result, error)) {
	p.mu.Lock()
	p.invokeHook = fn
	p.mu.Unlock()
}

func (p *testToolPlugin) record(inv tools.Invocation) (hook func(ctx context.Context, spec tools.AgentSpec, inv tools.Invocation) (tools.Result, error)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.invocations = append(p.invocations, inv)
	return p.invokeHook
}

func (p *testToolPlugin) invocationsSnapshot() []tools.Invocation {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]tools.Invocation(nil), p.invocations...)
}

type testToolInstance struct {
	plugin *testToolPlugin
	spec   tools.AgentSpec
}

func (t *testToolInstance) Capabilities() []tools.Capability {
	return t.plugin.caps
}

func (t *testToolInstance) Invoke(ctx context.Context, inv tools.Invocation) (tools.Result, error) {
	hook := t.plugin.record(inv)
	if hook != nil {
		return hook(ctx, t.spec, inv)
	}
	return defaultTestToolInvoke(t.spec, inv)
}

func defaultTestToolInvoke(spec tools.AgentSpec, inv tools.Invocation) (tools.Result, error) {
	switch inv.Capability {
	case "echo":
		var args struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(inv.Arguments, &args)
		return tools.Result{Text: "ECHO[" + spec.Name + "]:" + args.Message}, nil
	case "status":
		return tools.Result{Text: "STATUS_OK"}, nil
	case "fail":
		return tools.Result{}, errors.New("模拟工具失败")
	default:
		return tools.Result{}, fmt.Errorf("不支持的测试能力: %s", inv.Capability)
	}
}

func newTestRegistry(t *testing.T, plugins ...*testToolPlugin) *tools.Registry {
	t.Helper()
	registry := tools.NewRegistry()
	for _, p := range plugins {
		if err := registry.Register(p); err != nil {
			t.Fatalf("register test plugin %q: %v", p.toolType, err)
		}
	}
	return registry
}

func echoCapability() tools.Capability {
	return tools.Capability{
		Name:        "echo",
		Description: "回显测试",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"message": map[string]any{"type": "string"},
			},
		},
	}
}

func failCapability() tools.Capability {
	return tools.Capability{Name: "fail", Description: "总是失败"}
}

func statusCapability() tools.Capability {
	return tools.Capability{
		Name:        "status",
		Description: "查看状态",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
	}
}

func eventsOfType(events []map[string]any, typ string) []map[string]any {
	out := make([]map[string]any, 0)
	for _, ev := range events {
		if ev["type"] == typ {
			out = append(out, ev)
		}
	}
	return out
}

func waitForEventCount(t *testing.T, col *hubEventCollector, typ string, want int, timeout time.Duration) []map[string]any {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		evs := eventsOfType(col.snapshot(), typ)
		if len(evs) >= want {
			return evs
		}
		time.Sleep(10 * time.Millisecond)
	}
	evs := eventsOfType(col.snapshot(), typ)
	t.Fatalf("ws events type %q count = %d, want %d", typ, len(evs), want)
	return nil
}

func messagesByPhase(detail *store.MeetingDetail, phaseKey string) []store.Message {
	out := make([]store.Message, 0)
	for _, m := range detail.Messages {
		if m.PhaseKey == phaseKey {
			out = append(out, m)
		}
	}
	return out
}

func callDeltas(turnText string, onDelta func(string) error) error {
	if onDelta == nil || turnText == "" {
		return nil
	}
	return onDelta(turnText)
}

func TestMeetingEngineToolAutoCallAndContext(t *testing.T) {
	f := newEngineFixture(t)

	plugin := newTestToolPlugin("test-echo", echoCapability())
	registry := newTestRegistry(t, plugin)
	toolAgent := f.createToolAgent("代码评审专家", "技术评估", "test-echo", "{}")
	meeting := f.createMeetingWithTools("请专家评估技术风险", store.ProtocolPlanning, 1, f.pm.ID, []store.MeetingParticipant{f.participant(f.pm, "产品经理", 0)}, []store.Agent{toolAgent})

	hub := ws.NewHub()
	col := subscribeHub(t, hub, meeting.ID)
	fake := newDefaultEngineFake(f.pm.ID)
	fake.SetToolFn(func(ctx context.Context, req llm.ChatRequest, onDelta func(string) error) (llm.AssistantTurn, error) {
		last := req.Messages[len(req.Messages)-1]
		if req.Hints.PhaseKey == "propose" && last.Role == "user" {
			return llm.AssistantTurn{
				ToolCalls:    []llm.ToolCall{{ID: "call_1", Name: "tool_0_echo", Arguments: `{"message":"risks"}`}},
				FinishReason: "tool_calls",
			}, nil
		}
		if req.Hints.PhaseKey == "propose" && last.Role == "tool" {
			text := "结合工具意见：ECHO[代码评审专家]:risks 的建议如下"
			if err := callDeltas(text, onDelta); err != nil {
				return llm.AssistantTurn{}, err
			}
			return llm.AssistantTurn{Content: text, FinishReason: "stop"}, nil
		}
		text := "普通发言-" + req.Hints.PhaseKey
		if err := callDeltas(text, onDelta); err != nil {
			return llm.AssistantTurn{}, err
		}
		return llm.AssistantTurn{Content: text, FinishReason: "stop"}, nil
	})

	engine := NewMeetingEngine(f.st, fake, hub, 40, nil, registry)
	if err := engine.Start(context.Background(), meeting.ID); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitForStatus(t, f.st, meeting.ID, store.MeetingStatusAwaitingConfirmation, 10*time.Second)

	detail, err := f.st.GetMeetingDetail(context.Background(), meeting.ID)
	if err != nil {
		t.Fatalf("GetMeetingDetail: %v", err)
	}
	if len(detail.Messages) != 5 {
		t.Fatalf("messages len = %d, want 5: %+v", len(detail.Messages), detail.Messages)
	}
	toolMsg := detail.Messages[1]
	if toolMsg.SenderType != store.SenderTypeTool || toolMsg.SenderAgentID != toolAgent.ID ||
		toolMsg.SenderName != "代码评审专家" || toolMsg.Role != "技术评估" ||
		toolMsg.Content != "ECHO[代码评审专家]:risks" ||
		toolMsg.PhaseKey != "propose" || toolMsg.PhaseIndex != 1 || toolMsg.Round != 1 {
		t.Fatalf("tool message mismatch: %+v", toolMsg)
	}
	finalMsg := detail.Messages[2]
	if finalMsg.SenderType != store.SenderTypeAgent || finalMsg.SenderName != "产品经理" ||
		finalMsg.Content != "结合工具意见：ECHO[代码评审专家]:risks 的建议如下" {
		t.Fatalf("participant final message mismatch: %+v", finalMsg)
	}
	if detail.Messages[0].PhaseKey != "frame" || detail.Messages[3].PhaseKey != "challenge" || detail.Messages[4].PhaseKey != "converge" {
		t.Fatalf("message phase order mismatch: %+v", detail.Messages)
	}
	for _, ph := range detail.Phases {
		if ph.Status != store.PhaseStatusDone || ph.Artifact == nil {
			t.Errorf("phase %s not done with artifact: %+v", ph.PhaseKey, ph)
		}
	}
	if len(detail.ActionItems) == 0 {
		t.Error("summary action items missing")
	}

	// 阶段产物与总结请求应包含工具消息内容。
	artifactReqs := fake.requestsByKind(llm.KindPhaseArtifact, false)
	foundProposeArtifact := false
	for _, req := range artifactReqs {
		if req.Hints.PhaseKey != "propose" {
			continue
		}
		foundProposeArtifact = true
		if !strings.Contains(req.Messages[1].Content, "ECHO[代码评审专家]:risks") {
			t.Errorf("propose artifact prompt missing tool content: %s", req.Messages[1].Content)
		}
	}
	if !foundProposeArtifact {
		t.Fatal("propose artifact request not found")
	}
	summaryReqs := fake.requestsByKind(llm.KindSummary, false)
	if len(summaryReqs) == 0 {
		t.Fatal("summary request not found")
	}
	if !strings.Contains(summaryReqs[0].Messages[1].Content, "ECHO[代码评审专家]:risks") {
		t.Errorf("summary prompt missing tool content: %s", summaryReqs[0].Messages[1].Content)
	}

	// 工具调用请求：tools 规格、system 指引、assistant(tool_calls)+tool 消息。
	toolReqs := fake.toolRequests()
	if len(toolReqs) != 5 {
		t.Fatalf("tool requests len = %d, want 5", len(toolReqs))
	}
	proposeReqs := make([]llm.ChatRequest, 0)
	for _, req := range toolReqs {
		if req.Hints.PhaseKey == "propose" {
			proposeReqs = append(proposeReqs, req)
		}
	}
	if len(proposeReqs) != 2 {
		t.Fatalf("propose tool requests len = %d, want 2", len(proposeReqs))
	}
	first := proposeReqs[0]
	if len(first.Tools) != 1 {
		t.Fatalf("tools len = %d, want 1", len(first.Tools))
	}
	spec := first.Tools[0]
	if spec.Name != "tool_0_echo" || spec.Description != "工具：代码评审专家（技术评估）。回显测试" {
		t.Errorf("tool spec mismatch: %+v", spec)
	}
	props, _ := spec.Parameters["properties"].(map[string]any)
	if _, ok := props["message"]; !ok {
		t.Errorf("tool spec parameters missing message: %+v", spec.Parameters)
	}
	if !strings.Contains(first.Messages[0].Content, "可用工具") || !strings.Contains(first.Messages[0].Content, "tool_0_echo") {
		t.Errorf("system prompt missing tool guidance: %s", first.Messages[0].Content)
	}
	second := proposeReqs[1]
	if len(second.Messages) != 4 {
		t.Fatalf("second round messages len = %d, want 4: %+v", len(second.Messages), second.Messages)
	}
	assistantMsg := second.Messages[2]
	if assistantMsg.Role != "assistant" || len(assistantMsg.ToolCalls) != 1 ||
		assistantMsg.ToolCalls[0].ID != "call_1" || assistantMsg.ToolCalls[0].Name != "tool_0_echo" {
		t.Errorf("assistant tool_calls message mismatch: %+v", assistantMsg)
	}
	convToolMsg := second.Messages[3]
	if convToolMsg.Role != "tool" || convToolMsg.ToolCallID != "call_1" ||
		convToolMsg.Content != "ECHO[代码评审专家]:risks" {
		t.Errorf("tool result message mismatch: %+v", convToolMsg)
	}

	// CallContext 字段与内容。
	invocations := plugin.invocationsSnapshot()
	if len(invocations) != 1 {
		t.Fatalf("invocations len = %d, want 1", len(invocations))
	}
	inv := invocations[0]
	if inv.Capability != "echo" || string(inv.Arguments) != `{"message":"risks"}` {
		t.Errorf("invocation capability/args mismatch: %+v", inv)
	}
	if inv.Agent.AgentID != toolAgent.ID || inv.Agent.Name != "代码评审专家" || inv.Agent.Role != "技术评估" ||
		inv.Agent.ToolType != "test-echo" || inv.Agent.Model != "gpt-tool" {
		t.Errorf("invocation agent spec mismatch: %+v", inv.Agent)
	}
	ctxData := inv.Context
	if ctxData.MeetingID != meeting.ID || ctxData.Topic != "请专家评估技术风险" || ctxData.Agenda != "确认目标与排期" ||
		ctxData.Protocol != store.ProtocolPlanning || ctxData.PhaseKey != "propose" {
		t.Errorf("call context basic fields mismatch: %+v", ctxData)
	}
	if ctxData.PhaseName == "" || ctxData.Goal == "" || ctxData.Instructions == "" {
		t.Errorf("call context phase fields missing: %+v", ctxData)
	}
	if len(ctxData.Transcript) == 0 {
		t.Fatal("call context transcript empty")
	}
	foundPrior := false
	for _, tr := range ctxData.Transcript {
		if tr.PhaseKey == "frame" && tr.SenderName == "产品经理" && tr.Content != "" {
			foundPrior = true
		}
	}
	if !foundPrior {
		t.Errorf("transcript missing prior phase message: %+v", ctxData.Transcript)
	}
	if len(ctxData.PriorArtifacts) != 1 || ctxData.PriorArtifacts[0].PhaseKey != "frame" ||
		ctxData.PriorArtifacts[0].Summary != "阶段小结-frame" || len(ctxData.PriorArtifacts[0].KeyFindings) == 0 {
		t.Errorf("prior artifacts mismatch: %+v", ctxData.PriorArtifacts)
	}
	if len(ctxData.UnresolvedIssues) == 0 || ctxData.UnresolvedIssues[0] != "通用未决问题" {
		t.Errorf("unresolved issues mismatch: %+v", ctxData.UnresolvedIssues)
	}

	// 广播事件：tool.status 与工具消息 message.created。
	waitForEventCount(t, col, protocol.TypeToolStatus, 2, 2*time.Second)
	waitForEvent(t, col, "message.created tool message", func(ev map[string]any) bool {
		msg, _ := ev["message"].(map[string]any)
		return ev["type"] == protocol.TypeMessageCreated && msg != nil && msg["senderType"] == store.SenderTypeTool
	}, 2*time.Second)
	events := col.snapshot()
	statusEvents := eventsOfType(events, protocol.TypeToolStatus)
	if len(statusEvents) != 2 {
		t.Fatalf("tool.status events len = %d, want 2: %+v", len(statusEvents), statusEvents)
	}
	running := statusEvents[0]
	for k, want := range map[string]any{
		"meetingId": meeting.ID, "phaseKey": "propose", "agentId": toolAgent.ID,
		"name": "代码评审专家", "toolType": "test-echo", "capability": "echo", "status": "running",
	} {
		if running[k] != want {
			t.Errorf("running tool.status[%q] = %v, want %v", k, running[k], want)
		}
	}
	done := statusEvents[1]
	if done["status"] != "done" || done["capability"] != "echo" {
		t.Errorf("done tool.status mismatch: %+v", done)
	}
	if _, ok := done["error"]; ok {
		t.Errorf("done tool.status should omit error: %+v", done)
	}
	foundToolMessageEvent := false
	for _, ev := range eventsOfType(events, protocol.TypeMessageCreated) {
		msg, _ := ev["message"].(map[string]any)
		if msg != nil && msg["senderType"] == store.SenderTypeTool && msg["content"] == "ECHO[代码评审专家]:risks" {
			foundToolMessageEvent = true
		}
	}
	if !foundToolMessageEvent {
		t.Error("message.created for tool message not broadcast")
	}
}

func TestMeetingEngineToolMultiBindingsUnknownAndCallLimit(t *testing.T) {
	f := newEngineFixture(t)

	pluginA := newTestToolPlugin("test-a", echoCapability(), failCapability())
	pluginB := newTestToolPlugin("test-b", statusCapability())
	registry := newTestRegistry(t, pluginA, pluginB)
	toolAgentA := f.createToolAgent("工具A", "技术评估", "test-a", "{}")
	toolAgentB := f.createToolAgent("工具B", "运维", "test-b", "{}")
	meeting := f.createMeetingWithTools("多工具会议", store.ProtocolPlanning, 1, f.pm.ID, []store.MeetingParticipant{f.participant(f.pm, "产品经理", 0)}, []store.Agent{toolAgentA, toolAgentB})

	fake := newDefaultEngineFake(f.pm.ID)
	fake.SetToolFn(func(ctx context.Context, req llm.ChatRequest, onDelta func(string) error) (llm.AssistantTurn, error) {
		last := req.Messages[len(req.Messages)-1]
		if req.Hints.PhaseKey == "frame" && last.Role == "user" {
			return llm.AssistantTurn{
				ToolCalls: []llm.ToolCall{
					{ID: "call_1", Name: "tool_0_echo", Arguments: `{"message":"a"}`},
					{ID: "call_2", Name: "unknown_tool", Arguments: `{}`},
					{ID: "call_3", Name: "tool_1_status", Arguments: `{}`},
					{ID: "call_4", Name: "tool_0_fail", Arguments: `{}`},
				},
				FinishReason: "tool_calls",
			}, nil
		}
		if req.Hints.PhaseKey == "frame" && last.Role == "tool" {
			text := "多工具完成"
			_ = callDeltas(text, onDelta)
			return llm.AssistantTurn{Content: text, FinishReason: "stop"}, nil
		}
		text := "普通发言-" + req.Hints.PhaseKey
		_ = callDeltas(text, onDelta)
		return llm.AssistantTurn{Content: text, FinishReason: "stop"}, nil
	})

	hub := ws.NewHub()
	col := subscribeHub(t, hub, meeting.ID)
	engine := NewMeetingEngine(f.st, fake, hub, 40, nil, registry)
	if err := engine.Start(context.Background(), meeting.ID); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitForStatus(t, f.st, meeting.ID, store.MeetingStatusAwaitingConfirmation, 10*time.Second)

	detail, err := f.st.GetMeetingDetail(context.Background(), meeting.ID)
	if err != nil {
		t.Fatalf("GetMeetingDetail: %v", err)
	}
	frameMsgs := messagesByPhase(detail, "frame")
	if len(frameMsgs) != 3 {
		t.Fatalf("frame messages len = %d, want 3 (2 tool + 1 agent): %+v", len(frameMsgs), frameMsgs)
	}
	if frameMsgs[0].SenderType != store.SenderTypeTool || frameMsgs[0].SenderName != "工具A" || frameMsgs[0].Content != "ECHO[工具A]:a" {
		t.Errorf("frameMsgs[0] mismatch: %+v", frameMsgs[0])
	}
	if frameMsgs[1].SenderType != store.SenderTypeTool || frameMsgs[1].SenderName != "工具B" || frameMsgs[1].Content != "STATUS_OK" {
		t.Errorf("frameMsgs[1] mismatch: %+v", frameMsgs[1])
	}
	if frameMsgs[2].SenderType != store.SenderTypeAgent || frameMsgs[2].Content != "多工具完成" {
		t.Errorf("frameMsgs[2] mismatch: %+v", frameMsgs[2])
	}
	if len(detail.Messages) != 6 {
		t.Fatalf("total messages = %d, want 6", len(detail.Messages))
	}
	for _, m := range detail.Messages {
		if m.SenderType == store.SenderTypeSystem {
			t.Errorf("unexpected system message: %+v", m)
		}
	}
	// fail 能力（第 4 个超额调用）不应被实际调用。
	if got := len(pluginA.invocationsSnapshot()); got != 1 {
		t.Errorf("pluginA invocations = %d, want 1 (only echo)", got)
	}
	if got := len(pluginB.invocationsSnapshot()); got != 1 {
		t.Errorf("pluginB invocations = %d, want 1 (status)", got)
	}

	// 工具规格与名称映射（含默认 InputSchema）。
	toolReqs := fake.toolRequests()
	var frameReqs []llm.ChatRequest
	for _, req := range toolReqs {
		if req.Hints.PhaseKey == "frame" {
			frameReqs = append(frameReqs, req)
		}
	}
	if len(frameReqs) != 2 {
		t.Fatalf("frame tool requests = %d, want 2", len(frameReqs))
	}
	specs := frameReqs[0].Tools
	if len(specs) != 3 {
		t.Fatalf("tool specs len = %d, want 3: %+v", len(specs), specs)
	}
	wantNames := []string{"tool_0_echo", "tool_0_fail", "tool_1_status"}
	for i, want := range wantNames {
		if specs[i].Name != want {
			t.Errorf("specs[%d].Name = %q, want %q", i, specs[i].Name, want)
		}
	}
	if specs[0].Description != "工具：工具A（技术评估）。回显测试" {
		t.Errorf("specs[0].Description = %q", specs[0].Description)
	}
	if specs[1].Parameters == nil || specs[1].Parameters["type"] != "object" {
		t.Errorf("nil InputSchema should default to object schema: %+v", specs[1].Parameters)
	}
	if props, ok := specs[1].Parameters["properties"].(map[string]any); !ok || props == nil {
		t.Errorf("default schema missing properties map: %+v", specs[1].Parameters)
	}

	second := frameReqs[1]
	if len(second.Messages) != 7 {
		t.Fatalf("second frame call messages len = %d, want 7 (system+user+assistant+4 tools): %+v", len(second.Messages), second.Messages)
	}
	assistantMsg := second.Messages[2]
	if assistantMsg.Role != "assistant" || len(assistantMsg.ToolCalls) != 4 {
		t.Fatalf("assistant tool calls mismatch: %+v", assistantMsg)
	}
	resultById := map[string]string{}
	for _, m := range second.Messages[3:] {
		if m.Role != "tool" {
			t.Errorf("expected tool role in conv, got %+v", m)
		}
		resultById[m.ToolCallID] = m.Content
	}
	if resultById["call_1"] != "ECHO[工具A]:a" {
		t.Errorf("call_1 result = %q", resultById["call_1"])
	}
	if !strings.Contains(resultById["call_2"], "未知工具") {
		t.Errorf("call_2 unknown tool result = %q", resultById["call_2"])
	}
	if resultById["call_3"] != "STATUS_OK" {
		t.Errorf("call_3 result = %q", resultById["call_3"])
	}
	if !strings.Contains(resultById["call_4"], "超过每轮最多 3 个工具调用上限") {
		t.Errorf("call_4 over limit result = %q", resultById["call_4"])
	}

	statusEvents := waitForEventCount(t, col, protocol.TypeToolStatus, 4, 2*time.Second)
	for _, ev := range statusEvents {
		if ev["status"] == "failed" {
			t.Errorf("unexpected failed status event: %+v", ev)
		}
	}
}

func TestMeetingEngineToolMultiRound(t *testing.T) {
	f := newEngineFixture(t)

	plugin := newTestToolPlugin("test-echo", echoCapability())
	registry := newTestRegistry(t, plugin)
	toolAgent := f.createToolAgent("代码评审专家", "技术评估", "test-echo", "{}")
	meeting := f.createMeetingWithTools("多轮工具会议", store.ProtocolPlanning, 1, f.pm.ID, []store.MeetingParticipant{f.participant(f.pm, "产品经理", 0)}, []store.Agent{toolAgent})

	fake := newDefaultEngineFake(f.pm.ID)
	var frameCalls atomic.Int32
	fake.SetToolFn(func(ctx context.Context, req llm.ChatRequest, onDelta func(string) error) (llm.AssistantTurn, error) {
		last := req.Messages[len(req.Messages)-1]
		if req.Hints.PhaseKey == "frame" {
			switch {
			case last.Role == "user":
				frameCalls.Add(1)
				return llm.AssistantTurn{ToolCalls: []llm.ToolCall{{ID: "call_r1", Name: "tool_0_echo", Arguments: `{"message":"r1"}`}}, FinishReason: "tool_calls"}, nil
			case last.Role == "tool" && frameCalls.Load() == 1:
				frameCalls.Add(1)
				return llm.AssistantTurn{ToolCalls: []llm.ToolCall{{ID: "call_r2", Name: "tool_0_echo", Arguments: `{"message":"r2"}`}}, FinishReason: "tool_calls"}, nil
			case last.Role == "tool" && frameCalls.Load() == 2:
				frameCalls.Add(1)
				text := "两轮工具后最终发言"
				_ = callDeltas(text, onDelta)
				return llm.AssistantTurn{Content: text, FinishReason: "stop"}, nil
			}
		}
		text := "普通发言-" + req.Hints.PhaseKey
		_ = callDeltas(text, onDelta)
		return llm.AssistantTurn{Content: text, FinishReason: "stop"}, nil
	})

	_, detail := f.startAndAwaitWithRegistry(t, fake, registry, meeting)
	frameMsgs := messagesByPhase(detail, "frame")
	if len(frameMsgs) != 3 {
		t.Fatalf("frame messages len = %d, want 3: %+v", len(frameMsgs), frameMsgs)
	}
	if frameMsgs[0].SenderType != store.SenderTypeTool || frameMsgs[0].Content != "ECHO[代码评审专家]:r1" {
		t.Errorf("frameMsgs[0] mismatch: %+v", frameMsgs[0])
	}
	if frameMsgs[1].SenderType != store.SenderTypeTool || frameMsgs[1].Content != "ECHO[代码评审专家]:r2" {
		t.Errorf("frameMsgs[1] mismatch: %+v", frameMsgs[1])
	}
	if frameMsgs[2].SenderType != store.SenderTypeAgent || frameMsgs[2].Content != "两轮工具后最终发言" {
		t.Errorf("frameMsgs[2] mismatch: %+v", frameMsgs[2])
	}
	toolReqs := fake.toolRequests()
	frameReqCount := 0
	for _, req := range toolReqs {
		if req.Hints.PhaseKey == "frame" {
			frameReqCount++
		}
	}
	if frameReqCount != 3 {
		t.Fatalf("frame tool request count = %d, want 3", frameReqCount)
	}
}

func TestMeetingEngineToolFailureWritesSystemMessageAndContinues(t *testing.T) {
	f := newEngineFixture(t)

	plugin := newTestToolPlugin("test-fail", failCapability())
	registry := newTestRegistry(t, plugin)
	toolAgent := f.createToolAgent("失败工具", "运维", "test-fail", "{}")
	meeting := f.createMeetingWithTools("工具失败会议", store.ProtocolPlanning, 1, f.pm.ID, []store.MeetingParticipant{f.participant(f.pm, "产品经理", 0)}, []store.Agent{toolAgent})

	hub := ws.NewHub()
	col := subscribeHub(t, hub, meeting.ID)
	fake := newDefaultEngineFake(f.pm.ID)
	fake.SetToolFn(func(ctx context.Context, req llm.ChatRequest, onDelta func(string) error) (llm.AssistantTurn, error) {
		last := req.Messages[len(req.Messages)-1]
		if req.Hints.PhaseKey == "frame" && last.Role == "user" {
			return llm.AssistantTurn{ToolCalls: []llm.ToolCall{{ID: "call_fail", Name: "tool_0_fail", Arguments: `{}`}}, FinishReason: "tool_calls"}, nil
		}
		if req.Hints.PhaseKey == "frame" && last.Role == "tool" {
			text := "失败后继续发言"
			_ = callDeltas(text, onDelta)
			return llm.AssistantTurn{Content: text, FinishReason: "stop"}, nil
		}
		text := "普通发言-" + req.Hints.PhaseKey
		_ = callDeltas(text, onDelta)
		return llm.AssistantTurn{Content: text, FinishReason: "stop"}, nil
	})

	engine := NewMeetingEngine(f.st, fake, hub, 40, nil, registry)
	if err := engine.Start(context.Background(), meeting.ID); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitForStatus(t, f.st, meeting.ID, store.MeetingStatusAwaitingConfirmation, 10*time.Second)

	detail, err := f.st.GetMeetingDetail(context.Background(), meeting.ID)
	if err != nil {
		t.Fatalf("GetMeetingDetail: %v", err)
	}
	for _, m := range detail.Messages {
		if m.SenderType == store.SenderTypeTool {
			t.Fatalf("failed tool should not create tool message: %+v", m)
		}
	}
	frameMsgs := messagesByPhase(detail, "frame")
	if len(frameMsgs) != 2 {
		t.Fatalf("frame messages len = %d, want 2 (system failure + agent final): %+v", len(frameMsgs), frameMsgs)
	}
	sysMsg := frameMsgs[0]
	wantSys := "[工具调用失败: 失败工具/fail: 模拟工具失败]"
	if sysMsg.SenderType != store.SenderTypeSystem || sysMsg.Content != wantSys || sysMsg.PhaseKey != "frame" {
		t.Errorf("system failure message mismatch: %+v", sysMsg)
	}
	if frameMsgs[1].SenderType != store.SenderTypeAgent || frameMsgs[1].Content != "失败后继续发言" {
		t.Errorf("agent final message after tool failure mismatch: %+v", frameMsgs[1])
	}
	if detail.Phases[0].Status != store.PhaseStatusDone || detail.Phases[0].Artifact == nil {
		t.Errorf("phase should still be DONE after tool failure: %+v", detail.Phases[0])
	}

	// 第二轮 ChatWithTools 的 tool 结果包含失败说明。
	var frameReqs []llm.ChatRequest
	for _, req := range fake.toolRequests() {
		if req.Hints.PhaseKey == "frame" {
			frameReqs = append(frameReqs, req)
		}
	}
	if len(frameReqs) != 2 {
		t.Fatalf("frame tool requests = %d, want 2", len(frameReqs))
	}
	lastConvMsg := frameReqs[1].Messages[len(frameReqs[1].Messages)-1]
	if lastConvMsg.Role != "tool" || lastConvMsg.ToolCallID != "call_fail" ||
		!strings.Contains(lastConvMsg.Content, "工具调用失败: 模拟工具失败") {
		t.Errorf("tool error result message mismatch: %+v", lastConvMsg)
	}

	statusEvents := waitForEventCount(t, col, protocol.TypeToolStatus, 2, 2*time.Second)
	if statusEvents[0]["status"] != "running" || statusEvents[1]["status"] != "failed" ||
		statusEvents[1]["error"] != "模拟工具失败" {
		t.Errorf("tool.status failure events mismatch: %+v", statusEvents)
	}
}

func TestMeetingEngineToolRoundLimitExhausted(t *testing.T) {
	f := newEngineFixture(t)

	plugin := newTestToolPlugin("test-echo", echoCapability())
	registry := newTestRegistry(t, plugin)
	toolAgent := f.createToolAgent("代码评审专家", "技术评估", "test-echo", "{}")
	meeting := f.createMeetingWithTools("轮数上限会议", store.ProtocolPlanning, 1, f.pm.ID, []store.MeetingParticipant{f.participant(f.pm, "产品经理", 0)}, []store.Agent{toolAgent})

	fake := newDefaultEngineFake(f.pm.ID)
	var seq atomic.Int32
	fake.SetToolFn(func(ctx context.Context, req llm.ChatRequest, onDelta func(string) error) (llm.AssistantTurn, error) {
		n := seq.Add(1)
		return llm.AssistantTurn{
			ToolCalls:    []llm.ToolCall{{ID: fmt.Sprintf("call_%d", n), Name: "tool_0_echo", Arguments: `{"message":"loop"}`}},
			FinishReason: "tool_calls",
		}, nil
	})

	_, detail := f.startAndAwaitWithRegistry(t, fake, registry, meeting)

	toolMsgs := 0
	systemMsgs := 0
	for _, m := range detail.Messages {
		switch m.SenderType {
		case store.SenderTypeTool:
			toolMsgs++
		case store.SenderTypeSystem:
			systemMsgs++
			if !strings.Contains(m.Content, "[发言失败: 产品经理: LLM 返回空内容]") {
				t.Errorf("unexpected system message: %+v", m)
			}
		case store.SenderTypeAgent:
			t.Errorf("unexpected agent message when loop exhausted: %+v", m)
		}
	}
	// 每阶段：2 次 speak 尝试 × 2 轮工具执行 × 1 个工具消息 = 4 条工具消息；共 4 阶段。
	if toolMsgs != 16 {
		t.Errorf("tool messages = %d, want 16", toolMsgs)
	}
	if systemMsgs != 4 {
		t.Errorf("system messages = %d, want 4", systemMsgs)
	}
	// 每阶段：2 次尝试 × (2 轮工具执行 + 1 次超限调用) = 6 次 ChatWithTools；共 24 次。
	if got := len(fake.toolRequests()); got != 24 {
		t.Errorf("ChatWithTools calls = %d, want 24", got)
	}
	for _, ph := range detail.Phases {
		if ph.Status != store.PhaseStatusDone || ph.Artifact == nil {
			t.Errorf("phase %s should be DONE because tool messages count as content: %+v", ph.PhaseKey, ph)
		}
	}
	if len(detail.ActionItems) == 0 {
		t.Error("summary missing action items")
	}
}

func TestMeetingEngineToolStopCancels(t *testing.T) {
	t.Run("stop after tool message marks phase done", func(t *testing.T) {
		f := newEngineFixture(t)

		plugin := newTestToolPlugin("test-echo", echoCapability())
		registry := newTestRegistry(t, plugin)
		toolAgent := f.createToolAgent("代码评审专家", "技术评估", "test-echo", "{}")
		meeting := f.createMeetingWithTools("工具的停止会议", store.ProtocolPlanning, 1, f.pm.ID, []store.MeetingParticipant{f.participant(f.pm, "产品经理", 0)}, []store.Agent{toolAgent})

		entered := make(chan struct{})
		var once sync.Once
		fake := newDefaultEngineFake(f.pm.ID)
		fake.SetToolFn(func(ctx context.Context, req llm.ChatRequest, onDelta func(string) error) (llm.AssistantTurn, error) {
			last := req.Messages[len(req.Messages)-1]
			if req.Hints.PhaseKey == "frame" && last.Role == "user" {
				return llm.AssistantTurn{ToolCalls: []llm.ToolCall{{ID: "call_1", Name: "tool_0_echo", Arguments: `{"message":"before-stop"}`}}, FinishReason: "tool_calls"}, nil
			}
			once.Do(func() { close(entered) })
			<-ctx.Done()
			return llm.AssistantTurn{}, ctx.Err()
		})

		engine := NewMeetingEngine(f.st, fake, nil, 40, nil, registry)
		if err := engine.Start(context.Background(), meeting.ID); err != nil {
			t.Fatalf("Start: %v", err)
		}
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for second tool round to start")
		}
		if err := engine.Stop(context.Background(), meeting.ID); err != nil {
			t.Fatalf("Stop: %v", err)
		}
		detail := waitForStatus(t, f.st, meeting.ID, store.MeetingStatusAwaitingConfirmation, 10*time.Second)

		if detail.Phases[0].Status != store.PhaseStatusDone || detail.Phases[0].Artifact == nil {
			t.Errorf("phase 0 should be DONE with tool message: %+v", detail.Phases[0])
		}
		for _, ph := range detail.Phases[1:] {
			if ph.Status != store.PhaseStatusSkipped {
				t.Errorf("phase %s should be SKIPPED after stop: %s", ph.PhaseKey, ph.Status)
			}
		}
		if len(detail.Messages) != 1 {
			t.Fatalf("messages len = %d, want 1 tool message: %+v", len(detail.Messages), detail.Messages)
		}
		if detail.Messages[0].SenderType != store.SenderTypeTool || detail.Messages[0].Content != "ECHO[代码评审专家]:before-stop" {
			t.Errorf("tool message mismatch: %+v", detail.Messages[0])
		}
	})

	t.Run("stop during tool invocation skips phase", func(t *testing.T) {
		f := newEngineFixture(t)

		entered := make(chan struct{})
		var once sync.Once
		plugin := newTestToolPlugin("test-echo", echoCapability())
		plugin.setInvokeHook(func(ctx context.Context, spec tools.AgentSpec, inv tools.Invocation) (tools.Result, error) {
			once.Do(func() { close(entered) })
			<-ctx.Done()
			return tools.Result{}, ctx.Err()
		})
		registry := newTestRegistry(t, plugin)
		toolAgent := f.createToolAgent("阻塞工具", "技术评估", "test-echo", "{}")
		meeting := f.createMeetingWithTools("工具阻塞停止会议", store.ProtocolPlanning, 1, f.pm.ID, []store.MeetingParticipant{f.participant(f.pm, "产品经理", 0)}, []store.Agent{toolAgent})

		fake := newDefaultEngineFake(f.pm.ID)
		fake.SetToolFn(func(ctx context.Context, req llm.ChatRequest, onDelta func(string) error) (llm.AssistantTurn, error) {
			return llm.AssistantTurn{ToolCalls: []llm.ToolCall{{ID: "call_1", Name: "tool_0_echo", Arguments: `{"message":"block"}`}}, FinishReason: "tool_calls"}, nil
		})

		engine := NewMeetingEngine(f.st, fake, nil, 40, nil, registry)
		if err := engine.Start(context.Background(), meeting.ID); err != nil {
			t.Fatalf("Start: %v", err)
		}
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for tool invocation")
		}
		if err := engine.Stop(context.Background(), meeting.ID); err != nil {
			t.Fatalf("Stop: %v", err)
		}
		detail := waitForStatus(t, f.st, meeting.ID, store.MeetingStatusAwaitingConfirmation, 10*time.Second)
		for _, ph := range detail.Phases {
			if ph.Status != store.PhaseStatusSkipped {
				t.Errorf("phase %s should be SKIPPED when stopped during tool invocation: %s", ph.PhaseKey, ph.Status)
			}
		}
		if len(detail.Messages) != 0 {
			t.Fatalf("messages len = %d, want 0 after canceled tool invocation: %+v", len(detail.Messages), detail.Messages)
		}
	})
}

// nonToolClient 仅实现 llm.Client，不实现 ToolCallingClient，用于验证降级路径。
type nonToolClient struct {
	mu           sync.Mutex
	validAgentID string
	chatReqs     []llm.ChatRequest
	streamReqs   []llm.ChatRequest
}

func (c *nonToolClient) Chat(ctx context.Context, req llm.ChatRequest) (string, error) {
	c.mu.Lock()
	c.chatReqs = append(c.chatReqs, req)
	c.mu.Unlock()
	switch req.Kind {
	case llm.KindPhaseArtifact:
		return defaultArtifactJSON(req.Hints.PhaseKey), nil
	case llm.KindSummary:
		return defaultSummaryJSON(c.validAgentID, req.Hints.CompletionCheckItems), nil
	default:
		return "普通文本", nil
	}
}

func (c *nonToolClient) ChatStream(ctx context.Context, req llm.ChatRequest, onDelta func(delta string) error) (string, error) {
	c.mu.Lock()
	c.streamReqs = append(c.streamReqs, req)
	c.mu.Unlock()
	full := "降级发言-" + req.Hints.PhaseKey
	if onDelta != nil {
		if err := onDelta(full); err != nil {
			return "", err
		}
	}
	return full, nil
}

func (c *nonToolClient) snapshotStreamReqs() []llm.ChatRequest {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]llm.ChatRequest(nil), c.streamReqs...)
}

func TestToolNameSanitizeAndTruncateResult(t *testing.T) {
	used := map[string]bool{}
	first := uniqueToolName("tool_0_get.status!", used)
	if first != "tool_0_get_status_" {
		t.Errorf("sanitized name = %q, want tool_0_get_status_", first)
	}
	// 同名冲突时追加序号，且长度不超过 64。
	longBase := "tool_0_" + strings.Repeat("a", 80)
	longName := uniqueToolName(longBase, used)
	if len(longName) != 64 {
		t.Errorf("long name len = %d, want 64", len(longName))
	}
	dup := uniqueToolName("tool_0_get.status!", used)
	if dup == first || dup != "tool_0_get_status__2" {
		t.Errorf("duplicate name = %q, want tool_0_get_status__2", dup)
	}
	used[dup] = true
	dup3 := uniqueToolName("tool_0_get.status!", used)
	if dup3 != "tool_0_get_status__3" {
		t.Errorf("third name = %q, want tool_0_get_status__3", dup3)
	}

	short := "小结果"
	if got := truncateToolResult(short); got != short {
		t.Errorf("short result changed: %q", got)
	}
	long := strings.Repeat("风险点", 4000) // > 8KB 且含多字节字符
	truncated := truncateToolResult(long)
	if len(truncated) > maxToolResultBytes {
		t.Errorf("truncated len = %d, want <= %d", len(truncated), maxToolResultBytes)
	}
	if !strings.HasSuffix(truncated, toolResultSuffix) {
		t.Errorf("truncated result missing suffix")
	}
	if !strings.HasPrefix(long, strings.TrimSuffix(truncated, toolResultSuffix)) {
		t.Errorf("truncated result is not a prefix of original")
	}
}

func TestMeetingEngineToolFallback(t *testing.T) {
	t.Run("registry nil falls back to ChatStream", func(t *testing.T) {
		f := newEngineFixture(t)

		toolAgent := f.createToolAgent("代码评审专家", "技术评估", "test-echo", "{}")
		meeting := f.createMeetingWithTools("无注册表会议", store.ProtocolPlanning, 1, f.pm.ID, []store.MeetingParticipant{f.participant(f.pm, "产品经理", 0)}, []store.Agent{toolAgent})

		fake := newDefaultEngineFake(f.pm.ID)
		fake.SetToolFn(func(ctx context.Context, req llm.ChatRequest, onDelta func(string) error) (llm.AssistantTurn, error) {
			t.Errorf("ChatWithTools should not be called when registry is nil")
			return llm.AssistantTurn{Content: "不应出现"}, nil
		})
		_, detail := f.startAndAwaitWithRegistry(t, fake, nil, meeting)
		if got := len(fake.toolRequests()); got != 0 {
			t.Errorf("ChatWithTools calls = %d, want 0", got)
		}
		streamReqs := fake.requestsByKind(llm.KindSpeech, true)
		if len(streamReqs) != 4 {
			t.Fatalf("speech stream requests = %d, want 4", len(streamReqs))
		}
		for _, req := range streamReqs {
			if req.Tools != nil {
				t.Errorf("fallback request should not set Tools: %+v", req.Tools)
			}
			if len(req.Messages) > 0 && strings.Contains(req.Messages[0].Content, "可用工具") {
				t.Errorf("fallback system prompt should not contain tool guidance: %s", req.Messages[0].Content)
			}
		}
		if len(detail.Messages) != 4 {
			t.Fatalf("messages len = %d, want 4", len(detail.Messages))
		}
		for _, m := range detail.Messages {
			if m.SenderType != store.SenderTypeAgent {
				t.Errorf("fallback should only have agent messages: %+v", m)
			}
		}
	})

	t.Run("client without ToolCallingClient falls back to ChatStream", func(t *testing.T) {
		f := newEngineFixture(t)

		plugin := newTestToolPlugin("test-echo", echoCapability())
		registry := newTestRegistry(t, plugin)
		toolAgent := f.createToolAgent("代码评审专家", "技术评估", "test-echo", "{}")
		meeting := f.createMeetingWithTools("客户端不支持工具会议", store.ProtocolPlanning, 1, f.pm.ID, []store.MeetingParticipant{f.participant(f.pm, "产品经理", 0)}, []store.Agent{toolAgent})

		client := &nonToolClient{validAgentID: f.pm.ID}
		_, detail := f.startAndAwaitWithRegistry(t, client, registry, meeting)
		streamReqs := client.snapshotStreamReqs()
		if len(streamReqs) != 4 {
			t.Fatalf("stream requests = %d, want 4", len(streamReqs))
		}
		for _, req := range streamReqs {
			if req.Tools != nil {
				t.Errorf("fallback request should not set Tools: %+v", req.Tools)
			}
			if strings.Contains(req.Messages[0].Content, "可用工具") {
				t.Errorf("fallback system prompt should not contain tool guidance: %s", req.Messages[0].Content)
			}
		}
		if len(detail.Messages) != 4 {
			t.Fatalf("messages len = %d, want 4", len(detail.Messages))
		}
		for _, m := range detail.Messages {
			if m.SenderType != store.SenderTypeAgent {
				t.Errorf("fallback should only have agent messages: %+v", m)
			}
		}
		if len(plugin.invocationsSnapshot()) != 0 {
			t.Error("plugin should not be invoked in fallback path")
		}
	})

	t.Run("no tools meeting keeps original path even with registry and tool client", func(t *testing.T) {
		f := newEngineFixture(t)

		plugin := newTestToolPlugin("test-echo", echoCapability())
		registry := newTestRegistry(t, plugin)
		meeting := f.createMeeting("无工具会议", store.ProtocolPlanning, 1, f.pm.ID, []store.MeetingParticipant{f.participant(f.pm, "产品经理", 0)})

		fake := newDefaultEngineFake(f.pm.ID)
		fake.SetToolFn(func(ctx context.Context, req llm.ChatRequest, onDelta func(string) error) (llm.AssistantTurn, error) {
			t.Errorf("ChatWithTools should not be called for no-tool meeting")
			return llm.AssistantTurn{Content: "不应出现"}, nil
		})
		_, detail := f.startAndAwaitWithRegistry(t, fake, registry, meeting)
		if got := len(fake.toolRequests()); got != 0 {
			t.Errorf("ChatWithTools calls = %d, want 0", got)
		}
		if got := len(fake.requestsByKind(llm.KindSpeech, true)); got != 4 {
			t.Errorf("speech stream requests = %d, want 4", got)
		}
		if len(detail.Messages) != 4 {
			t.Fatalf("messages len = %d, want 4", len(detail.Messages))
		}
	})
}
