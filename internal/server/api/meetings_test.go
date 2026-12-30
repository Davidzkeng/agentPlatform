package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"agentplatform/internal/llm"
	"agentplatform/internal/server/core"
	"agentplatform/internal/store"
)

type meetingTestFixture struct {
	env    store.Environment
	host   store.Agent
	pm     store.Agent
	dev    store.Agent
	qa     store.Agent
	all    []store.Agent
	byName map[string]store.Agent
}

func setupMeetingFixture(t *testing.T, a *testAPI) meetingTestFixture {
	t.Helper()
	host := a.createAgent("项目经理", "主持人/项目经理")
	pm := a.createAgent("产品经理", "产品经理")
	dev := a.createAgent("研发负责人", "研发负责人")
	qa := a.createAgent("测试负责人", "测试负责人")
	env := a.createEnvironment("产品周会")
	for _, agent := range []store.Agent{host, pm, dev, qa} {
		a.addMember(env.ID, agent.ID, "")
	}
	return meetingTestFixture{
		env:    env,
		host:   host,
		pm:     pm,
		dev:    dev,
		qa:     qa,
		all:    []store.Agent{host, pm, dev, qa},
		byName: map[string]store.Agent{"host": host, "pm": pm, "dev": dev, "qa": qa},
	}
}

func TestCreateMeetingManualAutoRoute(t *testing.T) {
	a := newTestAPI(t)
	f := setupMeetingFixture(t, a)

	rec := a.do(http.MethodPost, "/api/environments/"+f.env.ID+"/meetings", map[string]any{
		"topic":               "Q1 版本上线计划",
		"agenda":              "确认目标、排期与分工",
		"participantAgentIds": []string{f.host.ID, f.pm.ID, f.dev.ID, f.qa.ID},
		"hostAgentId":         f.host.ID,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create meeting status = %d: %s", rec.Code, rec.Body.String())
	}
	rawBody := rec.Body.String()
	for _, want := range []string{`"keyPoints":[]`, `"decisions":[]`, `"unresolvedIssues":[]`, `"completionCheck":[]`, `"messages":[]`, `"actionItems":[]`} {
		if !strings.Contains(rawBody, want) {
			t.Errorf("response should contain %s, got: %s", want, rawBody)
		}
	}
	detail := decodeBody[store.MeetingDetail](t, rec)
	if detail.ID == "" || detail.EnvironmentID != f.env.ID || detail.Topic != "Q1 版本上线计划" || detail.Agenda != "确认目标、排期与分工" {
		t.Fatalf("created meeting fields mismatch: %+v", detail.Meeting)
	}
	if detail.Status != store.MeetingStatusDraft {
		t.Errorf("status = %q, want DRAFT", detail.Status)
	}
	if detail.Protocol != store.ProtocolPlanning {
		t.Errorf("protocol = %q, want planning", detail.Protocol)
	}
	if detail.ProtocolSource != store.ProtocolSourceAuto {
		t.Errorf("protocolSource = %q, want auto", detail.ProtocolSource)
	}
	if strings.TrimSpace(detail.ProtocolReason) == "" {
		t.Error("protocolReason should not be empty")
	}
	if detail.RoleMode != store.RoleModeManual {
		t.Errorf("roleMode = %q, want manual", detail.RoleMode)
	}
	if detail.PhaseRounds != 1 {
		t.Errorf("phaseRounds = %d, want 1", detail.PhaseRounds)
	}
	if detail.AutoRoleCount != 0 {
		t.Errorf("manual mode autoRoleCount = %d, want 0", detail.AutoRoleCount)
	}
	if detail.HostAgentID != f.host.ID {
		t.Errorf("hostAgentId = %q, want %q", detail.HostAgentID, f.host.ID)
	}

	// 参与人快照：按传入顺序，speakOrder 0..n-1，roleSource=agent。
	if len(detail.Participants) != 4 {
		t.Fatalf("participants len = %d, want 4", len(detail.Participants))
	}
	wantNames := []string{"项目经理", "产品经理", "研发负责人", "测试负责人"}
	wantRoles := []string{"主持人/项目经理", "产品经理", "研发负责人", "测试负责人"}
	for i, p := range detail.Participants {
		if p.SpeakOrder != i {
			t.Errorf("participant[%d].speakOrder = %d, want %d", i, p.SpeakOrder, i)
		}
		if p.Name != wantNames[i] || p.Role != wantRoles[i] {
			t.Errorf("participant[%d] name/role = %q/%q, want %q/%q", i, p.Name, p.Role, wantNames[i], wantRoles[i])
		}
		if p.AgentID != f.all[i].ID {
			t.Errorf("participant[%d].agentId = %q, want %q", i, p.AgentID, f.all[i].ID)
		}
		if p.RoleSource != store.RoleSourceAgent {
			t.Errorf("participant[%d].roleSource = %q, want agent", i, p.RoleSource)
		}
		if p.Responsibilities == "" {
			t.Errorf("participant[%d].responsibilities should be snapshotted", i)
		}
	}

	// 4 阶段快照。
	if len(detail.Phases) != 4 {
		t.Fatalf("phases len = %d, want 4", len(detail.Phases))
	}
	wantPhaseKeys := []string{"frame", "propose", "challenge", "converge"}
	wantPhaseNames := []string{"目标与约束", "方案与分工", "风险与依赖", "计划收敛"}
	for i, ph := range detail.Phases {
		if ph.PhaseKey != wantPhaseKeys[i] || ph.OrderIndex != i || ph.Status != store.PhaseStatusPending {
			t.Errorf("phase[%d] mismatch: %+v", i, ph)
		}
		if ph.PhaseName != wantPhaseNames[i] {
			t.Errorf("phase[%d].phaseName = %q, want %q", i, ph.PhaseName, wantPhaseNames[i])
		}
		if strings.TrimSpace(ph.Goal) == "" || strings.TrimSpace(ph.Instructions) == "" {
			t.Errorf("phase[%d] goal/instructions should be snapshotted", i)
		}
		if ph.Artifact != nil {
			t.Errorf("phase[%d].artifact should be nil initially", i)
		}
	}
	if len(detail.Messages) != 0 || len(detail.ActionItems) != 0 {
		t.Errorf("messages/actionItems should be empty: %d/%d", len(detail.Messages), len(detail.ActionItems))
	}

	// GET 会议详情。
	rec = a.do(http.MethodGet, "/api/meetings/"+detail.ID, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get meeting status = %d: %s", rec.Code, rec.Body.String())
	}
	got := decodeBody[store.MeetingDetail](t, rec)
	if got.ID != detail.ID || got.Protocol != store.ProtocolPlanning || len(got.Participants) != 4 || len(got.Phases) != 4 {
		t.Fatalf("get meeting mismatch: %+v", got)
	}

	// 环境会议列表与环境详情包含该会议。
	rec = a.do(http.MethodGet, "/api/environments/"+f.env.ID+"/meetings", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list meetings status = %d: %s", rec.Code, rec.Body.String())
	}
	meetings := decodeBody[meetingsResponse](t, rec)
	if len(meetings.Meetings) != 1 || meetings.Meetings[0].ID != detail.ID {
		t.Fatalf("meetings list mismatch: %+v", meetings.Meetings)
	}
	rec = a.do(http.MethodGet, "/api/environments/"+f.env.ID, nil)
	envDetail := decodeBody[environmentDetailResponse](t, rec)
	if len(envDetail.Meetings) != 1 || envDetail.Meetings[0].ID != detail.ID {
		t.Fatalf("env detail meetings mismatch: %+v", envDetail.Meetings)
	}
	if len(envDetail.Members) != 4 {
		t.Fatalf("env detail members len = %d, want 4", len(envDetail.Members))
	}
}

func TestCreateMeetingManualProtocolAndDefaults(t *testing.T) {
	a := newTestAPI(t)
	f := setupMeetingFixture(t, a)

	// 手动指定协议、participantAgentIds 为空取全部成员、phaseRounds=2、无主持人。
	rec := a.do(http.MethodPost, "/api/environments/"+f.env.ID+"/meetings", map[string]any{
		"topic":       "消息队列选型",
		"protocol":    store.ProtocolDecisionSelection,
		"phaseRounds": 2,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create meeting status = %d: %s", rec.Code, rec.Body.String())
	}
	detail := decodeBody[store.MeetingDetail](t, rec)
	if detail.Protocol != store.ProtocolDecisionSelection {
		t.Errorf("protocol = %q, want decision_selection", detail.Protocol)
	}
	if detail.ProtocolSource != store.ProtocolSourceManual || detail.ProtocolReason != "手动指定协议" {
		t.Errorf("protocolSource/reason = %q/%q", detail.ProtocolSource, detail.ProtocolReason)
	}
	if detail.RoleMode != store.RoleModeManual || detail.PhaseRounds != 2 || detail.HostAgentID != "" {
		t.Errorf("meeting defaults mismatch: roleMode=%q phaseRounds=%d host=%q", detail.RoleMode, detail.PhaseRounds, detail.HostAgentID)
	}
	if len(detail.Participants) != 4 {
		t.Fatalf("default participants len = %d, want 4", len(detail.Participants))
	}
	for i, p := range detail.Participants {
		if p.SpeakOrder != i || p.RoleSource != store.RoleSourceAgent {
			t.Errorf("participant[%d] mismatch: %+v", i, p)
		}
	}
	wantPhaseNames := []string{"选项与标准", "选项论证", "权衡与质询", "选择与理由"}
	if len(detail.Phases) != 4 {
		t.Fatalf("phases len = %d, want 4", len(detail.Phases))
	}
	for i, ph := range detail.Phases {
		if ph.PhaseName != wantPhaseNames[i] {
			t.Errorf("phase[%d].phaseName = %q, want %q", i, ph.PhaseName, wantPhaseNames[i])
		}
	}

	// 手动模式忽略 autoRoleCount（即使不在 2–8 也不报错）。
	rec = a.do(http.MethodPost, "/api/environments/"+f.env.ID+"/meetings", map[string]any{
		"topic":               "手动模式忽略自动角色数",
		"protocol":            store.ProtocolPlanning,
		"roleMode":            store.RoleModeManual,
		"autoRoleCount":       99,
		"participantAgentIds": []string{f.dev.ID, f.pm.ID},
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("manual ignores autoRoleCount status = %d: %s", rec.Code, rec.Body.String())
	}
	sub := decodeBody[store.MeetingDetail](t, rec)
	if len(sub.Participants) != 2 || sub.Participants[0].AgentID != f.dev.ID || sub.Participants[1].AgentID != f.pm.ID {
		t.Fatalf("participant order mismatch: %+v", sub.Participants)
	}
	if sub.Participants[0].SpeakOrder != 0 || sub.Participants[1].SpeakOrder != 1 {
		t.Errorf("speakOrder mismatch: %+v", sub.Participants)
	}
}

func TestCreateMeetingAutoRoleMode(t *testing.T) {
	a := newTestAPI(t)
	f := setupMeetingFixture(t, a)

	// 默认 4 个自动角色；忽略 participantAgentIds。
	rec := a.do(http.MethodPost, "/api/environments/"+f.env.ID+"/meetings", map[string]any{
		"topic":               "线上支付故障排查",
		"roleMode":            store.RoleModeAuto,
		"participantAgentIds": []string{"not-exist", f.pm.ID},
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("auto roles status = %d: %s", rec.Code, rec.Body.String())
	}
	detail := decodeBody[store.MeetingDetail](t, rec)
	if detail.Protocol != store.ProtocolProblemSolving || detail.ProtocolSource != store.ProtocolSourceAuto {
		t.Errorf("protocol/protocolSource = %q/%q", detail.Protocol, detail.ProtocolSource)
	}
	if detail.RoleMode != store.RoleModeAuto || detail.AutoRoleCount != 4 || detail.HostAgentID != "" {
		t.Errorf("auto meeting fields mismatch: roleMode=%q autoRoleCount=%d host=%q", detail.RoleMode, detail.AutoRoleCount, detail.HostAgentID)
	}
	if len(detail.Participants) != 4 {
		t.Fatalf("auto participants len = %d, want 4", len(detail.Participants))
	}
	for i, p := range detail.Participants {
		if p.AgentID != "" {
			t.Errorf("participant[%d].agentId = %q, want empty", i, p.AgentID)
		}
		if p.RoleSource != store.RoleSourceGenerated {
			t.Errorf("participant[%d].roleSource = %q, want generated", i, p.RoleSource)
		}
		if p.SpeakOrder != i {
			t.Errorf("participant[%d].speakOrder = %d, want %d", i, p.SpeakOrder, i)
		}
		if p.Name == "" || p.Role == "" || p.Responsibilities == "" || p.SystemPrompt == "" {
			t.Errorf("participant[%d] fields should be non-empty: %+v", i, p)
		}
	}

	// 显式指定 2 个自动角色。
	rec = a.do(http.MethodPost, "/api/environments/"+f.env.ID+"/meetings", map[string]any{
		"topic":         "安全合规检查",
		"roleMode":      store.RoleModeAuto,
		"autoRoleCount": 2,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("auto roles count=2 status = %d: %s", rec.Code, rec.Body.String())
	}
	two := decodeBody[store.MeetingDetail](t, rec)
	if len(two.Participants) != 2 || two.AutoRoleCount != 2 {
		t.Fatalf("auto count=2 mismatch: participants=%d autoRoleCount=%d", len(two.Participants), two.AutoRoleCount)
	}
	if two.Protocol != store.ProtocolVerification {
		t.Errorf("protocol = %q, want verification", two.Protocol)
	}

	// 越界自动角色数。
	assertErrorResponse(t, a.do(http.MethodPost, "/api/environments/"+f.env.ID+"/meetings", map[string]any{
		"topic": "自动角色数过小", "roleMode": store.RoleModeAuto, "autoRoleCount": 1,
	}), http.StatusBadRequest, ErrorCodeBadRequest)
	assertErrorResponse(t, a.do(http.MethodPost, "/api/environments/"+f.env.ID+"/meetings", map[string]any{
		"topic": "自动角色数过大", "roleMode": store.RoleModeAuto, "autoRoleCount": 9,
	}), http.StatusBadRequest, ErrorCodeBadRequest)

	// 自动模式不允许指定主持人。
	assertErrorResponse(t, a.do(http.MethodPost, "/api/environments/"+f.env.ID+"/meetings", map[string]any{
		"topic": "自动模式带主持人", "roleMode": store.RoleModeAuto, "hostAgentId": f.host.ID,
	}), http.StatusBadRequest, ErrorCodeBadRequest)
}

func TestCreateMeetingWithToolsSnapshot(t *testing.T) {
	a := newTestAPI(t)
	f := setupMeetingFixture(t, a)

	cliConfig := json.RawMessage(`{"command":"/bin/sh","args":["-c","printf ok"],"promptMode":"stdin","timeoutSeconds":30}`)
	rec := a.do(http.MethodPost, "/api/agents", agentRequest{
		Name:             "代码评审工具",
		Role:             "技术评估专家",
		Responsibilities: "评审代码与技术风险",
		SystemPrompt:     "你是技术评估专家",
		Model:            "gpt-tool",
		Temperature:      0.25,
		ToolType:         "cli",
		ToolConfig:       cliConfig,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create tool agent status = %d: %s", rec.Code, rec.Body.String())
	}
	cliTool := decodeBody[store.Agent](t, rec)
	llmTool := a.createAgent("专家顾问", "技术评估")

	rec = a.do(http.MethodPost, "/api/environments/"+f.env.ID+"/meetings", map[string]any{
		"topic":               "请专家评估技术风险",
		"protocol":            store.ProtocolPlanning,
		"participantAgentIds": []string{f.host.ID, f.pm.ID},
		"hostAgentId":         f.host.ID,
		// 故意包含空串与重复，验证按顺序去空、去重。
		"toolAgentIds": []string{cliTool.ID, "  ", cliTool.ID, llmTool.ID},
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create meeting with tools status = %d: %s", rec.Code, rec.Body.String())
	}
	detail := decodeBody[store.MeetingDetail](t, rec)
	if len(detail.Tools) != 2 {
		t.Fatalf("tools len = %d, want 2: %+v", len(detail.Tools), detail.Tools)
	}
	first := detail.Tools[0]
	if first.ID == "" || first.MeetingID != detail.ID || first.OrderIndex != 0 || first.CreatedAt.IsZero() {
		t.Errorf("tools[0] meta mismatch: %+v", first)
	}
	if first.AgentID != cliTool.ID || first.Name != "代码评审工具" || first.Role != "技术评估专家" ||
		first.Responsibilities != "评审代码与技术风险" || first.SystemPrompt != "你是技术评估专家" ||
		first.ToolType != "cli" || first.Model != "gpt-tool" || first.Temperature != 0.25 {
		t.Errorf("tools[0] snapshot mismatch: %+v", first)
	}
	var cfg map[string]any
	if err := json.Unmarshal(first.ToolConfig, &cfg); err != nil {
		t.Fatalf("decode tools[0].toolConfig: %v (%s)", err, first.ToolConfig)
	}
	if cfg["command"] != "/bin/sh" || cfg["promptMode"] != "stdin" {
		t.Errorf("tools[0].toolConfig mismatch: %s", first.ToolConfig)
	}
	second := detail.Tools[1]
	if second.AgentID != llmTool.ID || second.Name != "专家顾问" || second.OrderIndex != 1 ||
		second.ToolType != "llm" || second.Temperature != llmTool.Temperature || second.MeetingID != detail.ID {
		t.Errorf("tools[1] snapshot mismatch: %+v", second)
	}

	// 详情包含 tools。
	rec = a.do(http.MethodGet, "/api/meetings/"+detail.ID, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get meeting status = %d: %s", rec.Code, rec.Body.String())
	}
	got := decodeBody[store.MeetingDetail](t, rec)
	if len(got.Tools) != 2 || got.Tools[0].ID != first.ID || got.Tools[1].ID != second.ID {
		t.Fatalf("detail tools mismatch: %+v", got.Tools)
	}
	if !strings.Contains(rec.Body.String(), `"tools":[{`) {
		t.Errorf("detail response should include tools array: %s", rec.Body.String())
	}

	// 导出包含 tools 且保留原字段。
	rec = a.do(http.MethodGet, "/api/meetings/"+detail.ID+"/export", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("export status = %d: %s", rec.Code, rec.Body.String())
	}
	exported := decodeBody[exportResponse](t, rec)
	if len(exported.Tools) != 2 || exported.Tools[0].AgentID != cliTool.ID || exported.Tools[0].ToolType != "cli" {
		t.Fatalf("export tools mismatch: %+v", exported.Tools)
	}
	var raw map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatalf("export invalid JSON: %v", err)
	}
	if _, ok := raw["tools"]; !ok {
		t.Errorf("export missing tools field: %v", raw)
	}
	if len(exported.Roles) != 2 || exported.Task.Topic != "请专家评估技术风险" {
		t.Errorf("export legacy fields mismatch: roles=%d task=%+v", len(exported.Roles), exported.Task)
	}
}

func TestCreateMeetingWithoutToolsKeepsEmptyArray(t *testing.T) {
	a := newTestAPI(t)
	f := setupMeetingFixture(t, a)

	rec := a.do(http.MethodPost, "/api/environments/"+f.env.ID+"/meetings", map[string]any{
		"topic":               "Q1 版本上线计划",
		"participantAgentIds": []string{f.host.ID, f.pm.ID},
		"hostAgentId":         f.host.ID,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create meeting status = %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, `"tools":[]`) {
		t.Errorf("no-tool meeting should include tools:[]: %s", body)
	}
	detail := decodeBody[store.MeetingDetail](t, rec)
	if detail.Tools == nil || len(detail.Tools) != 0 {
		t.Errorf("tools = %#v, want empty non-nil slice", detail.Tools)
	}

	rec = a.do(http.MethodGet, "/api/meetings/"+detail.ID+"/export", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("export status = %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"tools":[]`) {
		t.Errorf("no-tool export should include tools:[]: %s", rec.Body.String())
	}
	var raw map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatalf("export invalid JSON: %v", err)
	}
	for _, key := range []string{"task", "protocol", "routingJustification", "roles", "tools", "phaseArtifacts", "unresolvedIssues", "completionCheck", "finalAnswer", "transcript"} {
		if _, ok := raw[key]; !ok {
			t.Errorf("export missing top-level field %q", key)
		}
	}
}

func TestCreateMeetingToolValidation(t *testing.T) {
	a := newTestAPI(t)
	f := setupMeetingFixture(t, a)
	path := "/api/environments/" + f.env.ID + "/meetings"

	// 不存在的 toolAgentId → 400。
	assertErrorResponse(t, a.do(http.MethodPost, path, map[string]any{
		"topic": "不存在的工具", "participantAgentIds": []string{f.pm.ID}, "toolAgentIds": []string{"missing-tool-agent"},
	}), http.StatusBadRequest, ErrorCodeBadRequest)

	// manual 模式下工具 Agent 不能同时是参与人 → 400（参与人省略时取全部成员）。
	assertErrorResponse(t, a.do(http.MethodPost, path, map[string]any{
		"topic": "工具与参与人重叠", "participantAgentIds": []string{f.pm.ID, f.dev.ID}, "toolAgentIds": []string{f.pm.ID},
	}), http.StatusBadRequest, ErrorCodeBadRequest)
	assertErrorResponse(t, a.do(http.MethodPost, path, map[string]any{
		"topic": "工具与默认参与人重叠", "toolAgentIds": []string{f.host.ID},
	}), http.StatusBadRequest, ErrorCodeBadRequest)

	// Agent 的 toolType 未注册 → 400。
	ghost := &store.Agent{Name: "幽灵工具", Role: "未知工具", ToolType: "ghost", ToolConfig: json.RawMessage(`{}`)}
	if err := a.store.CreateAgent(context.Background(), ghost); err != nil {
		t.Fatalf("create ghost agent: %v", err)
	}
	assertErrorResponse(t, a.do(http.MethodPost, path, map[string]any{
		"topic": "未注册工具类型", "participantAgentIds": []string{f.pm.ID}, "toolAgentIds": []string{ghost.ID},
	}), http.StatusBadRequest, ErrorCodeBadRequest)

	// 以上失败均未创建会议。
	if meetings := decodeBody[meetingsResponse](t, a.do(http.MethodGet, "/api/environments/"+f.env.ID+"/meetings", nil)); len(meetings.Meetings) != 0 {
		t.Fatalf("invalid creates should not persist meetings, got %d", len(meetings.Meetings))
	}

	// auto 模式允许工具 Agent（即使该 Agent 也在环境中）。
	toolAgent := a.createAgent("自动模式工具", "技术评估")
	rec := a.do(http.MethodPost, path, map[string]any{
		"topic":         "自动模式带工具",
		"roleMode":      store.RoleModeAuto,
		"autoRoleCount": 2,
		"toolAgentIds":  []string{toolAgent.ID},
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("auto role + tool status = %d: %s", rec.Code, rec.Body.String())
	}
	detail := decodeBody[store.MeetingDetail](t, rec)
	if detail.RoleMode != store.RoleModeAuto || len(detail.Participants) != 2 {
		t.Fatalf("auto meeting mismatch: %+v", detail.Meeting)
	}
	if len(detail.Tools) != 1 || detail.Tools[0].AgentID != toolAgent.ID || detail.Tools[0].OrderIndex != 0 {
		t.Fatalf("auto meeting tools mismatch: %+v", detail.Tools)
	}
}

func TestCreateMeetingToolSkipsRegistryCheckWhenToolsNil(t *testing.T) {
	a := newTestAPIWith(t, func(d *Deps) { d.Tools = nil })
	env := a.createEnvironment("无注册表环境")
	ghost := &store.Agent{Name: "幽灵工具", Role: "未知工具", ToolType: "ghost", ToolConfig: json.RawMessage(`{}`)}
	if err := a.store.CreateAgent(context.Background(), ghost); err != nil {
		t.Fatalf("create ghost agent: %v", err)
	}
	participant := a.createAgent("参与人", "产品经理")
	a.addMember(env.ID, participant.ID, "")
	rec := a.do(http.MethodPost, "/api/environments/"+env.ID+"/meetings", map[string]any{
		"topic":               "注册表为空时仍可创建会议",
		"participantAgentIds": []string{participant.ID},
		"toolAgentIds":        []string{ghost.ID},
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	detail := decodeBody[store.MeetingDetail](t, rec)
	if len(detail.Tools) != 1 || detail.Tools[0].AgentID != ghost.ID || detail.Tools[0].ToolType != "ghost" {
		t.Fatalf("tools snapshot mismatch: %+v", detail.Tools)
	}
}

func TestCreateMeetingValidation(t *testing.T) {
	a := newTestAPI(t)
	f := setupMeetingFixture(t, a)
	path := "/api/environments/" + f.env.ID + "/meetings"

	// 环境不存在。
	assertErrorResponse(t, a.do(http.MethodPost, "/api/environments/not-exist/meetings", map[string]any{"topic": "t"}), http.StatusNotFound, ErrorCodeNotFound)
	// 议题为空。
	assertErrorResponse(t, a.do(http.MethodPost, path, map[string]any{"topic": "  "}), http.StatusBadRequest, ErrorCodeBadRequest)
	// 非法协议。
	assertErrorResponse(t, a.do(http.MethodPost, path, map[string]any{"topic": "t", "protocol": "unknown"}), http.StatusBadRequest, ErrorCodeBadRequest)
	// 非法角色模式。
	assertErrorResponse(t, a.do(http.MethodPost, path, map[string]any{"topic": "t", "roleMode": "auto_x"}), http.StatusBadRequest, ErrorCodeBadRequest)
	// phaseRounds 越界。
	assertErrorResponse(t, a.do(http.MethodPost, path, map[string]any{"topic": "t", "phaseRounds": 0}), http.StatusBadRequest, ErrorCodeBadRequest)
	assertErrorResponse(t, a.do(http.MethodPost, path, map[string]any{"topic": "t", "phaseRounds": 4}), http.StatusBadRequest, ErrorCodeBadRequest)
	// 非法 JSON。
	assertErrorResponse(t, a.do(http.MethodPost, path, "{bad"), http.StatusBadRequest, ErrorCodeBadRequest)

	// 参与人不存在或非环境成员。
	assertErrorResponse(t, a.do(http.MethodPost, path, map[string]any{
		"topic": "t", "participantAgentIds": []string{"not-exist"},
	}), http.StatusBadRequest, ErrorCodeBadRequest)
	outsider := a.createAgent("外部顾问", "顾问")
	assertErrorResponse(t, a.do(http.MethodPost, path, map[string]any{
		"topic": "t", "participantAgentIds": []string{outsider.ID},
	}), http.StatusBadRequest, ErrorCodeBadRequest)
	// 重复参与人。
	assertErrorResponse(t, a.do(http.MethodPost, path, map[string]any{
		"topic": "t", "participantAgentIds": []string{f.pm.ID, f.pm.ID},
	}), http.StatusBadRequest, ErrorCodeBadRequest)
	// 空参与人 ID。
	assertErrorResponse(t, a.do(http.MethodPost, path, map[string]any{
		"topic": "t", "participantAgentIds": []string{"  "},
	}), http.StatusBadRequest, ErrorCodeBadRequest)
	// 主持人不在本次参与人中。
	assertErrorResponse(t, a.do(http.MethodPost, path, map[string]any{
		"topic": "t", "participantAgentIds": []string{f.pm.ID}, "hostAgentId": f.host.ID,
	}), http.StatusBadRequest, ErrorCodeBadRequest)
	// 主持人不存在。
	assertErrorResponse(t, a.do(http.MethodPost, path, map[string]any{
		"topic": "t", "participantAgentIds": []string{f.pm.ID}, "hostAgentId": "not-exist",
	}), http.StatusBadRequest, ErrorCodeBadRequest)

	// 环境无成员且未指定参与人 → 400。
	emptyEnv := a.createEnvironment("空环境")
	assertErrorResponse(t, a.do(http.MethodPost, "/api/environments/"+emptyEnv.ID+"/meetings", map[string]any{
		"topic": "空环境会议",
	}), http.StatusBadRequest, ErrorCodeBadRequest)

	// 确认以上失败均未创建会议。
	meetings := decodeBody[meetingsResponse](t, a.do(http.MethodGet, "/api/environments/"+f.env.ID+"/meetings", nil))
	if len(meetings.Meetings) != 0 {
		t.Fatalf("invalid creates should not persist meetings, got %d", len(meetings.Meetings))
	}
}

type brokenLLM struct{}

func (brokenLLM) Chat(context.Context, llm.ChatRequest) (string, error) {
	return "", errors.New("llm unavailable")
}

func (brokenLLM) ChatStream(context.Context, llm.ChatRequest, func(string) error) (string, error) {
	return "", errors.New("llm unavailable")
}

func TestCreateMeetingRouteAndRolesFallbackWhenLLMUnavailable(t *testing.T) {
	a := newTestAPIWith(t, func(d *Deps) { d.LLM = nil })
	f := setupMeetingFixture(t, a)

	rec := a.do(http.MethodPost, "/api/environments/"+f.env.ID+"/meetings", map[string]any{
		"topic": "数据库连接超时排查",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("nil llm create status = %d: %s", rec.Code, rec.Body.String())
	}
	detail := decodeBody[store.MeetingDetail](t, rec)
	if detail.Protocol != store.ProtocolProblemSolving || detail.ProtocolSource != store.ProtocolSourceAuto || detail.ProtocolReason == "" {
		t.Errorf("nil llm routing mismatch: protocol=%q source=%q reason=%q", detail.Protocol, detail.ProtocolSource, detail.ProtocolReason)
	}

	// 自动角色 + 无 LLM → 模板兜底。
	rec = a.do(http.MethodPost, "/api/environments/"+f.env.ID+"/meetings", map[string]any{
		"topic": "Q1 版本上线计划", "roleMode": store.RoleModeAuto, "autoRoleCount": 3,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("nil llm auto roles status = %d: %s", rec.Code, rec.Body.String())
	}
	autoDetail := decodeBody[store.MeetingDetail](t, rec)
	if autoDetail.Protocol != store.ProtocolPlanning {
		t.Errorf("protocol = %q, want planning", autoDetail.Protocol)
	}
	if len(autoDetail.Participants) != 3 {
		t.Fatalf("auto participants len = %d, want 3", len(autoDetail.Participants))
	}
	if autoDetail.Participants[0].Name != "产品经理" || autoDetail.Participants[1].Name != "技术负责人" || autoDetail.Participants[2].Name != "架构师" {
		t.Errorf("fallback templates mismatch: %+v", autoDetail.Participants)
	}
	for _, p := range autoDetail.Participants {
		if p.RoleSource != store.RoleSourceGenerated || p.AgentID != "" || p.SystemPrompt == "" {
			t.Errorf("generated participant mismatch: %+v", p)
		}
	}

	// LLM 失败 → 关键词规则兜底。
	b := newTestAPIWith(t, func(d *Deps) { d.LLM = brokenLLM{} })
	fb := setupMeetingFixture(t, b)
	rec = b.do(http.MethodPost, "/api/environments/"+fb.env.ID+"/meetings", map[string]any{
		"topic": "两套方案对比",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("broken llm create status = %d: %s", rec.Code, rec.Body.String())
	}
	brokenDetail := decodeBody[store.MeetingDetail](t, rec)
	if brokenDetail.Protocol != store.ProtocolDecisionSelection || brokenDetail.ProtocolSource != store.ProtocolSourceAuto {
		t.Errorf("broken llm routing mismatch: %+v", brokenDetail.Meeting)
	}
}

func TestGetPopulatedMeetingExportAndDelete(t *testing.T) {
	a := newTestAPI(t)
	f := setupMeetingFixture(t, a)
	ctx := context.Background()

	rec := a.do(http.MethodPost, "/api/environments/"+f.env.ID+"/meetings", map[string]any{
		"topic":               "Q1 版本上线计划",
		"agenda":              "确认目标与排期",
		"protocol":            store.ProtocolPlanning,
		"participantAgentIds": []string{f.host.ID, f.pm.ID, f.dev.ID, f.qa.ID},
		"hostAgentId":         f.host.ID,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create meeting status = %d: %s", rec.Code, rec.Body.String())
	}
	created := decodeBody[store.MeetingDetail](t, rec)

	// 直接通过 store 写入总结、产物、消息与待办，验证导出聚合。
	if err := a.store.UpdateMeetingSummary(ctx, created.ID, "最终总结", []string{"要点一", "要点二"}, []string{"决议一"},
		[]store.UnresolvedIssue{{ID: "u1", Text: "上线时间待确认", PhaseKey: "challenge", Status: store.UnresolvedIssueStatusOpen}},
		[]store.CompletionCheckItem{{Item: "目标与范围明确", Passed: true, Note: "已明确"}},
	); err != nil {
		t.Fatalf("UpdateMeetingSummary: %v", err)
	}
	if err := a.store.CreateActionItems(ctx, []store.ActionItem{{
		MeetingID: created.ID, Title: "明确目标与范围", Description: "梳理目标", AssigneeAgentID: f.pm.ID, Priority: store.PriorityHigh,
	}}); err != nil {
		t.Fatalf("CreateActionItems: %v", err)
	}
	if err := a.store.AddMessage(ctx, &store.Message{
		MeetingID: created.ID, PhaseKey: "frame", PhaseIndex: 0, Round: 1, SenderType: store.SenderTypeAgent,
		SenderAgentID: f.pm.ID, SenderName: f.pm.Name, Role: f.pm.Role, Content: "我认为先明确目标。",
		CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("AddMessage: %v", err)
	}
	if err := a.store.SavePhaseArtifact(ctx, created.ID, "frame", store.PhaseArtifact{
		Summary: "阶段小结", KeyFindings: []string{"发现一"}, Decisions: []string{"决议一"}, UnresolvedIssues: []string{"未决一"},
	}); err != nil {
		t.Fatalf("SavePhaseArtifact: %v", err)
	}
	if err := a.store.UpdateMeetingStatus(ctx, created.ID, store.MeetingStatusAwaitingConfirmation, "converge"); err != nil {
		t.Fatalf("UpdateMeetingStatus: %v", err)
	}

	// GET 详情。
	rec = a.do(http.MethodGet, "/api/meetings/"+created.ID, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get meeting status = %d: %s", rec.Code, rec.Body.String())
	}
	detail := decodeBody[store.MeetingDetail](t, rec)
	if detail.Status != store.MeetingStatusAwaitingConfirmation || detail.Summary != "最终总结" ||
		len(detail.KeyPoints) != 2 || len(detail.Decisions) != 1 || len(detail.UnresolvedIssues) != 1 ||
		len(detail.CompletionCheck) != 1 || len(detail.Messages) != 1 || len(detail.ActionItems) != 1 {
		t.Fatalf("populated detail mismatch: %+v", detail)
	}

	// 导出 AgendaFlow 风格 JSON。
	rec = a.do(http.MethodGet, "/api/meetings/"+created.ID+"/export", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("export status = %d: %s", rec.Code, rec.Body.String())
	}
	var raw map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatalf("export invalid JSON: %v", err)
	}
	for _, key := range []string{"task", "protocol", "routingJustification", "roles", "phaseArtifacts", "unresolvedIssues", "completionCheck", "finalAnswer", "transcript"} {
		if _, ok := raw[key]; !ok {
			t.Errorf("export missing top-level field %q", key)
		}
	}
	exported := decodeBody[exportResponse](t, rec)
	if exported.Task.Topic != "Q1 版本上线计划" || exported.Task.Agenda != "确认目标与排期" {
		t.Errorf("export task mismatch: %+v", exported.Task)
	}
	if exported.Protocol != store.ProtocolPlanning || exported.RoutingJustification != "手动指定协议" {
		t.Errorf("export protocol/routing mismatch: %q/%q", exported.Protocol, exported.RoutingJustification)
	}
	if len(exported.Roles) != 4 || len(exported.PhaseArtifacts) != 4 || len(exported.Transcript) != 1 {
		t.Fatalf("export arrays len mismatch: roles=%d artifacts=%d transcript=%d",
			len(exported.Roles), len(exported.PhaseArtifacts), len(exported.Transcript))
	}
	if exported.PhaseArtifacts[0].PhaseKey != "frame" || exported.PhaseArtifacts[0].PhaseName != "目标与约束" ||
		exported.PhaseArtifacts[0].OrderIndex != 0 || exported.PhaseArtifacts[0].Status != store.PhaseStatusPending ||
		exported.PhaseArtifacts[0].Artifact == nil || exported.PhaseArtifacts[0].Artifact.Summary != "阶段小结" {
		t.Errorf("export phaseArtifacts[0] mismatch: %+v", exported.PhaseArtifacts[0])
	}
	if len(exported.UnresolvedIssues) != 1 || exported.UnresolvedIssues[0].Text != "上线时间待确认" {
		t.Errorf("export unresolvedIssues mismatch: %+v", exported.UnresolvedIssues)
	}
	if len(exported.CompletionCheck) != 1 || exported.CompletionCheck[0].Item != "目标与范围明确" || !exported.CompletionCheck[0].Passed {
		t.Errorf("export completionCheck mismatch: %+v", exported.CompletionCheck)
	}
	if exported.FinalAnswer.Summary != "最终总结" || len(exported.FinalAnswer.KeyPoints) != 2 ||
		len(exported.FinalAnswer.Decisions) != 1 || len(exported.FinalAnswer.ActionItems) != 1 ||
		exported.FinalAnswer.ActionItems[0].Title != "明确目标与范围" {
		t.Errorf("export finalAnswer mismatch: %+v", exported.FinalAnswer)
	}
	if exported.Transcript[0].PhaseKey != "frame" || exported.Transcript[0].Content == "" {
		t.Errorf("export transcript mismatch: %+v", exported.Transcript[0])
	}

	// 删除会议。
	rec = a.do(http.MethodDelete, "/api/meetings/"+created.ID, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete meeting status = %d: %s", rec.Code, rec.Body.String())
	}
	assertErrorResponse(t, a.do(http.MethodGet, "/api/meetings/"+created.ID, nil), http.StatusNotFound, ErrorCodeNotFound)
	assertErrorResponse(t, a.do(http.MethodGet, "/api/meetings/"+created.ID+"/export", nil), http.StatusNotFound, ErrorCodeNotFound)
	assertErrorResponse(t, a.do(http.MethodDelete, "/api/meetings/"+created.ID, nil), http.StatusNotFound, ErrorCodeNotFound)
}

func TestMeetingEngineEndpointsNotImplementedWhenEngineNil(t *testing.T) {
	a := newTestAPI(t)
	f := setupMeetingFixture(t, a)

	rec := a.do(http.MethodPost, "/api/environments/"+f.env.ID+"/meetings", map[string]any{"topic": "Q1 版本上线计划"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create meeting status = %d: %s", rec.Code, rec.Body.String())
	}
	meeting := decodeBody[store.MeetingDetail](t, rec)

	for _, action := range []string{"start", "stop", "confirm", "retry-summary"} {
		t.Run(action, func(t *testing.T) {
			rec := a.do(http.MethodPost, "/api/meetings/"+meeting.ID+"/"+action, nil)
			env := assertErrorResponse(t, rec, http.StatusNotImplemented, ErrorCodeNotImplemented)
			if env.Error.Message == "" {
				t.Error("message should not be empty")
			}
		})
	}

	// 会议不存在时优先返回 404。
	for _, action := range []string{"start", "stop", "confirm", "retry-summary"} {
		t.Run("not_found_"+action, func(t *testing.T) {
			assertErrorResponse(t, a.do(http.MethodPost, "/api/meetings/not-exist/"+action, nil), http.StatusNotFound, ErrorCodeNotFound)
		})
	}

	// 状态不应变化。
	got := decodeBody[store.MeetingDetail](t, a.do(http.MethodGet, "/api/meetings/"+meeting.ID, nil))
	if got.Status != store.MeetingStatusDraft {
		t.Errorf("status = %q, want DRAFT", got.Status)
	}
}

type fakeEngine struct {
	mu          sync.Mutex
	calls       []string
	lastID      string
	lastPayload core.ConfirmPayload
	startFn     func(ctx context.Context, meetingID string) error
	stopFn      func(ctx context.Context, meetingID string) error
	confirmFn   func(ctx context.Context, meetingID string, payload core.ConfirmPayload) error
	retryFn     func(ctx context.Context, meetingID string) error
}

func (f *fakeEngine) record(call, meetingID string) {
	f.mu.Lock()
	f.calls = append(f.calls, call)
	f.lastID = meetingID
	f.mu.Unlock()
}

func (f *fakeEngine) Start(ctx context.Context, meetingID string) error {
	f.record("start", meetingID)
	if f.startFn != nil {
		return f.startFn(ctx, meetingID)
	}
	return nil
}

func (f *fakeEngine) Stop(ctx context.Context, meetingID string) error {
	f.record("stop", meetingID)
	if f.stopFn != nil {
		return f.stopFn(ctx, meetingID)
	}
	return nil
}

func (f *fakeEngine) Confirm(ctx context.Context, meetingID string, payload core.ConfirmPayload) error {
	f.record("confirm", meetingID)
	f.mu.Lock()
	f.lastPayload = payload
	f.mu.Unlock()
	if f.confirmFn != nil {
		return f.confirmFn(ctx, meetingID, payload)
	}
	return nil
}

func (f *fakeEngine) RetrySummary(ctx context.Context, meetingID string) error {
	f.record("retry-summary", meetingID)
	if f.retryFn != nil {
		return f.retryFn(ctx, meetingID)
	}
	return nil
}

func (f *fakeEngine) callsSnapshot() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func TestMeetingEngineEndpointsWithFakeEngine(t *testing.T) {
	fake := &fakeEngine{}
	a := newTestAPIWith(t, func(d *Deps) { d.Engine = fake })
	f := setupMeetingFixture(t, a)

	rec := a.do(http.MethodPost, "/api/environments/"+f.env.ID+"/meetings", map[string]any{"topic": "Q1 版本上线计划"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create meeting status = %d: %s", rec.Code, rec.Body.String())
	}
	meeting := decodeBody[store.MeetingDetail](t, rec)

	for _, action := range []string{"start", "stop", "retry-summary"} {
		rec := a.do(http.MethodPost, "/api/meetings/"+meeting.ID+"/"+action, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d: %s", action, rec.Code, rec.Body.String())
		}
		ok := decodeBody[map[string]bool](t, rec)
		if !ok["ok"] {
			t.Errorf("%s response = %v, want ok=true", action, ok)
		}
	}

	// confirm 解析请求体为 ConfirmPayload。
	rec = a.do(http.MethodPost, "/api/meetings/"+meeting.ID+"/confirm", map[string]any{
		"summary":   "人工修改总结",
		"keyPoints": []string{"要点A"},
		"decisions": []string{"决议A"},
		"unresolvedIssues": []map[string]any{
			{"id": "u1", "text": "未决问题", "phaseKey": "frame", "status": "open"},
		},
		"actionItems": []map[string]any{
			{"id": "ai1", "title": "改标题", "description": "描述", "assigneeAgentId": f.pm.ID, "priority": "high"},
		},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("confirm status = %d: %s", rec.Code, rec.Body.String())
	}
	if ok := decodeBody[map[string]bool](t, rec); !ok["ok"] {
		t.Errorf("confirm response = %v, want ok=true", ok)
	}

	calls := fake.callsSnapshot()
	wantCalls := []string{"start", "stop", "retry-summary", "confirm"}
	if len(calls) != len(wantCalls) {
		t.Fatalf("engine calls = %v, want %v", calls, wantCalls)
	}
	for i, want := range wantCalls {
		if calls[i] != want {
			t.Errorf("call[%d] = %q, want %q", i, calls[i], want)
		}
	}
	if fake.lastID != meeting.ID {
		t.Errorf("engine lastID = %q, want %q", fake.lastID, meeting.ID)
	}
	payload := fake.lastPayload
	if payload.Summary == nil || *payload.Summary != "人工修改总结" {
		t.Errorf("payload.Summary mismatch: %+v", payload.Summary)
	}
	if payload.KeyPoints == nil || len(*payload.KeyPoints) != 1 || (*payload.KeyPoints)[0] != "要点A" {
		t.Errorf("payload.KeyPoints mismatch: %+v", payload.KeyPoints)
	}
	if payload.Decisions == nil || len(*payload.Decisions) != 1 || (*payload.Decisions)[0] != "决议A" {
		t.Errorf("payload.Decisions mismatch: %+v", payload.Decisions)
	}
	if payload.UnresolvedIssues == nil || len(*payload.UnresolvedIssues) != 1 ||
		(*payload.UnresolvedIssues)[0].ID != "u1" || (*payload.UnresolvedIssues)[0].Status != "open" {
		t.Errorf("payload.UnresolvedIssues mismatch: %+v", payload.UnresolvedIssues)
	}
	if payload.ActionItems == nil || len(*payload.ActionItems) != 1 {
		t.Fatalf("payload.ActionItems mismatch: %+v", payload.ActionItems)
	}
	item := (*payload.ActionItems)[0]
	if item.ID != "ai1" || item.Title != "改标题" || item.Description != "描述" ||
		item.AssigneeAgentID != f.pm.ID || item.Priority != "high" {
		t.Errorf("payload.ActionItems[0] mismatch: %+v", item)
	}

	// 空请求体允许（ConfirmPayload 保持零值）。
	rec = a.do(http.MethodPost, "/api/meetings/"+meeting.ID+"/confirm", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("confirm with empty body status = %d: %s", rec.Code, rec.Body.String())
	}
	if fake.lastPayload.Summary != nil || fake.lastPayload.ActionItems != nil {
		t.Errorf("empty confirm payload should be zero value: %+v", fake.lastPayload)
	}

	// 非法 JSON 请求体 → 400。
	assertErrorResponse(t, a.do(http.MethodPost, "/api/meetings/"+meeting.ID+"/confirm", "{bad"), http.StatusBadRequest, ErrorCodeBadRequest)
}

func TestMeetingEngineErrorMapping(t *testing.T) {
	tests := []struct {
		name       string
		err        error
		wantStatus int
		wantCode   string
	}{
		{name: "not_found", err: errors.New("会议不存在"), wantStatus: http.StatusNotFound, wantCode: ErrorCodeNotFound},
		{name: "conflict_state", err: errors.New("当前会议状态不允许开始"), wantStatus: http.StatusConflict, wantCode: ErrorCodeConflict},
		{name: "bad_request", err: errors.New("参数无效"), wantStatus: http.StatusBadRequest, wantCode: ErrorCodeBadRequest},
		{name: "internal", err: errors.New("boom"), wantStatus: http.StatusInternalServerError, wantCode: ErrorCodeInternal},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeEngine{startFn: func(context.Context, string) error { return tc.err }}
			a := newTestAPIWith(t, func(d *Deps) { d.Engine = fake })
			f := setupMeetingFixture(t, a)
			rec := a.do(http.MethodPost, "/api/environments/"+f.env.ID+"/meetings", map[string]any{"topic": "Q1 版本上线计划"})
			meeting := decodeBody[store.MeetingDetail](t, rec)

			rec = a.do(http.MethodPost, "/api/meetings/"+meeting.ID+"/start", nil)
			assertErrorResponse(t, rec, tc.wantStatus, tc.wantCode)
		})
	}
}
