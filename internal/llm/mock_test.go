package llm

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func mockChat(t *testing.T, req ChatRequest) string {
	t.Helper()
	out, err := NewMockClient().Chat(context.Background(), req)
	if err != nil {
		t.Fatalf("Mock Chat returned error: %v", err)
	}
	switch req.Kind {
	case KindRoute, KindRoles, KindPhaseArtifact, KindSummary:
		if !json.Valid([]byte(out)) {
			t.Fatalf("output is not valid JSON: %s", out)
		}
	}
	return out
}

func TestMockRouteKeywordsAndDefault(t *testing.T) {
	tests := []struct {
		name     string
		topic    string
		expected string
	}{
		{name: "planning", topic: "Q1 版本上线计划", expected: "planning"},
		{name: "planning_排期", topic: "双十一活动排期", expected: "planning"},
		{name: "planning_里程碑", topic: "重构项目里程碑评审", expected: "planning"},
		{name: "problem_solving_故障", topic: "线上支付服务故障复盘", expected: "problem_solving"},
		{name: "problem_solving_报错", topic: "发布后接口报错分析", expected: "problem_solving"},
		{name: "problem_solving_根因", topic: "定位内存泄漏根因", expected: "problem_solving"},
		{name: "problem_solving_排查", topic: "数据库连接超时排查", expected: "problem_solving"},
		{name: "verification_验证", topic: "上线前配置验证", expected: "verification"},
		{name: "verification_规则", topic: "权限规则评审", expected: "verification"},
		{name: "verification_证据", topic: "关键主张的证据核对", expected: "verification"},
		{name: "verification_一致性", topic: "多端数据一致性核查", expected: "verification"},
		{name: "verification_检查", topic: "安全合规检查", expected: "verification"},
		{name: "decision_selection_选型", topic: "消息队列选型", expected: "decision_selection"},
		{name: "decision_selection_对比", topic: "两套方案对比", expected: "decision_selection"},
		{name: "decision_selection_选择", topic: "最终技术路线选择", expected: "decision_selection"},
		{name: "decision_selection_决策", topic: "预算分配决策", expected: "decision_selection"},
		{name: "default", topic: "团队周会", expected: "problem_solving"},
	}

	client := NewMockClient()
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			out, err := client.Chat(context.Background(), ChatRequest{
				Kind:  KindRoute,
				Hints: RequestHints{Topic: tc.topic},
			})
			if err != nil {
				t.Fatalf("Chat error: %v", err)
			}
			var resp struct {
				Protocol string `json:"protocol"`
				Reason   string `json:"reason"`
			}
			if err := json.Unmarshal([]byte(out), &resp); err != nil {
				t.Fatalf("invalid JSON: %v (%s)", err, out)
			}
			if resp.Protocol != tc.expected {
				t.Errorf("protocol = %q, want %q (output=%s)", resp.Protocol, tc.expected, out)
			}
			if strings.TrimSpace(resp.Reason) == "" {
				t.Errorf("reason should not be empty")
			}
		})
	}
}

func TestMockRouteFallsBackToLastUserMessage(t *testing.T) {
	out := mockChat(t, ChatRequest{
		Kind: KindRoute,
		Messages: []Message{
			{Role: "system", Content: "system prompt"},
			{Role: "user", Content: "请分析数据库选型对比"},
		},
	})
	var resp struct {
		Protocol string `json:"protocol"`
		Reason   string `json:"reason"`
	}
	if err := json.Unmarshal([]byte(out), &resp); err != nil {
		t.Fatalf("invalid JSON: %v (%s)", err, out)
	}
	if resp.Protocol != "decision_selection" {
		t.Errorf("protocol = %q, want decision_selection", resp.Protocol)
	}
}

func TestMockRoles(t *testing.T) {
	type rolesResp struct {
		Roles []mockRole `json:"roles"`
	}

	t.Run("explicit count", func(t *testing.T) {
		out := mockChat(t, ChatRequest{Kind: KindRoles, Hints: RequestHints{RoleCount: 4, Topic: "Q1 版本上线计划"}})
		var resp rolesResp
		if err := json.Unmarshal([]byte(out), &resp); err != nil {
			t.Fatalf("invalid JSON: %v (%s)", err, out)
		}
		if len(resp.Roles) != 4 {
			t.Fatalf("roles len = %d, want 4", len(resp.Roles))
		}
		for i, r := range resp.Roles {
			if strings.TrimSpace(r.Name) == "" || strings.TrimSpace(r.Role) == "" ||
				strings.TrimSpace(r.Responsibilities) == "" || strings.TrimSpace(r.SystemPrompt) == "" {
				t.Errorf("role[%d] has empty field: %+v", i, r)
			}
		}
		if resp.Roles[0].Name != "产品经理" {
			t.Errorf("first role = %q, want 产品经理", resp.Roles[0].Name)
		}
	})

	t.Run("parse count from user message", func(t *testing.T) {
		out := mockChat(t, ChatRequest{
			Kind: KindRoles,
			Messages: []Message{
				{Role: "user", Content: "请生成互补角色，角色数量：6"},
			},
		})
		var resp rolesResp
		if err := json.Unmarshal([]byte(out), &resp); err != nil {
			t.Fatalf("invalid JSON: %v", err)
		}
		if len(resp.Roles) != 6 {
			t.Errorf("roles len = %d, want 6", len(resp.Roles))
		}
	})

	t.Run("parse count with ascii colon", func(t *testing.T) {
		out := mockChat(t, ChatRequest{
			Kind:     KindRoles,
			Messages: []Message{{Role: "user", Content: "角色数量:3"}},
		})
		var resp rolesResp
		if err := json.Unmarshal([]byte(out), &resp); err != nil {
			t.Fatalf("invalid JSON: %v", err)
		}
		if len(resp.Roles) != 3 {
			t.Errorf("roles len = %d, want 3", len(resp.Roles))
		}
	})

	t.Run("default count", func(t *testing.T) {
		out := mockChat(t, ChatRequest{Kind: KindRoles})
		var resp rolesResp
		if err := json.Unmarshal([]byte(out), &resp); err != nil {
			t.Fatalf("invalid JSON: %v", err)
		}
		if len(resp.Roles) != 4 {
			t.Errorf("roles len = %d, want 4", len(resp.Roles))
		}
	})

	t.Run("clamp low", func(t *testing.T) {
		out := mockChat(t, ChatRequest{Kind: KindRoles, Hints: RequestHints{RoleCount: 1}})
		var resp rolesResp
		if err := json.Unmarshal([]byte(out), &resp); err != nil {
			t.Fatalf("invalid JSON: %v", err)
		}
		if len(resp.Roles) != 2 {
			t.Errorf("roles len = %d, want 2", len(resp.Roles))
		}
	})

	t.Run("clamp high", func(t *testing.T) {
		out := mockChat(t, ChatRequest{Kind: KindRoles, Hints: RequestHints{RoleCount: 20}})
		var resp rolesResp
		if err := json.Unmarshal([]byte(out), &resp); err != nil {
			t.Fatalf("invalid JSON: %v", err)
		}
		if len(resp.Roles) != 8 {
			t.Errorf("roles len = %d, want 8", len(resp.Roles))
		}
	})
}

func TestMockPhaseArtifact(t *testing.T) {
	t.Run("challenge has unresolved issue", func(t *testing.T) {
		out := mockChat(t, ChatRequest{
			Kind: KindPhaseArtifact,
			Hints: RequestHints{
				Topic:     "Q1 版本上线计划",
				PhaseKey:  "challenge",
				PhaseName: "风险与依赖",
				AgentRole: "记录员",
			},
			Messages: []Message{
				{Role: "user", Content: "请整理阶段产物"},
			},
		})
		var resp mockPhaseArtifactResponse
		if err := json.Unmarshal([]byte(out), &resp); err != nil {
			t.Fatalf("invalid JSON: %v (%s)", err, out)
		}
		if strings.TrimSpace(resp.Summary) == "" {
			t.Errorf("summary should not be empty")
		}
		if len(resp.KeyFindings) < 2 {
			t.Errorf("keyFindings len = %d, want >= 2", len(resp.KeyFindings))
		}
		if len(resp.Decisions) < 1 {
			t.Errorf("decisions len = %d, want >= 1", len(resp.Decisions))
		}
		if len(resp.UnresolvedIssues) != 1 {
			t.Errorf("unresolvedIssues len = %d, want 1", len(resp.UnresolvedIssues))
		}
		if !strings.Contains(resp.Summary, "Q1 版本上线计划") || !strings.Contains(resp.Summary, "记录员") {
			t.Errorf("summary should reference topic and agent role: %s", resp.Summary)
		}
	})

	for _, phaseKey := range []string{"frame", "propose", "converge"} {
		t.Run(phaseKey+" has no unresolved issue", func(t *testing.T) {
			out := mockChat(t, ChatRequest{
				Kind: KindPhaseArtifact,
				Hints: RequestHints{
					Topic:     "Q1 版本上线计划",
					PhaseKey:  phaseKey,
					PhaseName: "阶段名称",
				},
			})
			var resp mockPhaseArtifactResponse
			if err := json.Unmarshal([]byte(out), &resp); err != nil {
				t.Fatalf("invalid JSON: %v (%s)", err, out)
			}
			if len(resp.UnresolvedIssues) != 0 {
				t.Errorf("unresolvedIssues = %v, want empty", resp.UnresolvedIssues)
			}
			if !strings.Contains(out, `"unresolvedIssues":[]`) {
				t.Errorf("unresolvedIssues should marshal as empty array, got: %s", out)
			}
			if !json.Valid([]byte(out)) {
				t.Errorf("output is not valid JSON: %s", out)
			}
			if strings.TrimSpace(resp.Summary) == "" {
				t.Errorf("summary should not be empty")
			}
		})
	}
}

func TestMockSummary(t *testing.T) {
	type summaryResp struct {
		Summary          string                `json:"summary"`
		KeyPoints        []string              `json:"keyPoints"`
		Decisions        []string              `json:"decisions"`
		UnresolvedIssues []string              `json:"unresolvedIssues"`
		CompletionCheck  []mockCompletionCheck `json:"completionCheck"`
		ActionItems      []mockActionItem      `json:"actionItems"`
	}

	t.Run("with hints", func(t *testing.T) {
		out := mockChat(t, ChatRequest{
			Kind: KindSummary,
			Hints: RequestHints{
				Topic:                "Q1 版本上线计划",
				ParticipantIDs:       []string{"agent-1", "agent-2"},
				CompletionCheckItems: []string{"目标与范围明确", "关键步骤有负责人", "风险与依赖已列出"},
			},
		})
		var resp summaryResp
		if err := json.Unmarshal([]byte(out), &resp); err != nil {
			t.Fatalf("invalid JSON: %v (%s)", err, out)
		}
		if strings.TrimSpace(resp.Summary) == "" || !strings.Contains(resp.Summary, "Q1 版本上线计划") {
			t.Errorf("summary should reference topic: %q", resp.Summary)
		}
		if len(resp.KeyPoints) != 3 {
			t.Errorf("keyPoints len = %d, want 3", len(resp.KeyPoints))
		}
		if len(resp.Decisions) != 2 {
			t.Errorf("decisions len = %d, want 2", len(resp.Decisions))
		}
		if len(resp.UnresolvedIssues) != 1 {
			t.Errorf("unresolvedIssues len = %d, want 1", len(resp.UnresolvedIssues))
		}
		if len(resp.CompletionCheck) != 3 {
			t.Fatalf("completionCheck len = %d, want 3", len(resp.CompletionCheck))
		}
		wantItems := []string{"目标与范围明确", "关键步骤有负责人", "风险与依赖已列出"}
		for i, c := range resp.CompletionCheck {
			if c.Item != wantItems[i] {
				t.Errorf("completionCheck[%d].item = %q, want %q", i, c.Item, wantItems[i])
			}
			if !c.Passed {
				t.Errorf("completionCheck[%d].passed = false, want true", i)
			}
			if c.Note != "Mock 评估通过" {
				t.Errorf("completionCheck[%d].note = %q, want Mock 评估通过", i, c.Note)
			}
		}
		if len(resp.ActionItems) != 3 {
			t.Fatalf("actionItems len = %d, want 3", len(resp.ActionItems))
		}
		wantAssignees := []string{"agent-1", "agent-2", "agent-1"}
		wantPriorities := []string{"high", "medium", "low"}
		for i, item := range resp.ActionItems {
			if item.AssigneeAgentID == nil {
				t.Fatalf("actionItems[%d].assigneeAgentId = nil, want %s", i, wantAssignees[i])
			}
			if *item.AssigneeAgentID != wantAssignees[i] {
				t.Errorf("actionItems[%d].assigneeAgentId = %q, want %q", i, *item.AssigneeAgentID, wantAssignees[i])
			}
			if item.Priority != wantPriorities[i] {
				t.Errorf("actionItems[%d].priority = %q, want %q", i, item.Priority, wantPriorities[i])
			}
			if !strings.Contains(item.Title, "Q1 版本上线计划") {
				t.Errorf("actionItems[%d].title should reference topic: %q", i, item.Title)
			}
			if !strings.Contains(item.Description, "Q1 版本上线计划") {
				t.Errorf("actionItems[%d].description should reference topic: %q", i, item.Description)
			}
		}
	})

	t.Run("without hints", func(t *testing.T) {
		out := mockChat(t, ChatRequest{Kind: KindSummary})
		var resp summaryResp
		if err := json.Unmarshal([]byte(out), &resp); err != nil {
			t.Fatalf("invalid JSON: %v (%s)", err, out)
		}
		if len(resp.CompletionCheck) != 3 {
			t.Fatalf("default completionCheck len = %d, want 3", len(resp.CompletionCheck))
		}
		for i, c := range resp.CompletionCheck {
			if strings.TrimSpace(c.Item) == "" || !c.Passed || c.Note != "Mock 评估通过" {
				t.Errorf("completionCheck[%d] invalid: %+v", i, c)
			}
		}
		if len(resp.ActionItems) != 3 {
			t.Fatalf("actionItems len = %d, want 3", len(resp.ActionItems))
		}
		for i, item := range resp.ActionItems {
			if item.AssigneeAgentID != nil {
				t.Errorf("actionItems[%d].assigneeAgentId = %q, want nil", i, *item.AssigneeAgentID)
			}
		}
		if !strings.Contains(out, `"assigneeAgentId":null`) {
			t.Errorf("assigneeAgentId should marshal as null when no participants: %s", out)
		}
	})
}

func TestMockSpeech(t *testing.T) {
	roles := []struct {
		name string
		role string
	}{
		{name: "项目经理", role: "主持人/项目经理"},
		{name: "产品经理", role: "产品经理"},
		{name: "研发负责人", role: "研发负责人"},
		{name: "测试负责人", role: "测试负责人"},
		{name: "外部顾问", role: "顾问"},
	}

	seen := map[string]string{}
	for _, tc := range roles {
		out := mockChat(t, ChatRequest{
			Kind: KindSpeech,
			Hints: RequestHints{
				Topic:     "Q1 版本上线计划",
				PhaseKey:  "propose",
				PhaseName: "方案与分工",
				AgentName: tc.name,
				AgentRole: tc.role,
			},
		})
		if strings.TrimSpace(out) == "" {
			t.Fatalf("speech for %s is empty", tc.name)
		}
		if !strings.Contains(out, "Q1 版本上线计划") {
			t.Errorf("speech for %s should reference topic: %s", tc.name, out)
		}
		if !strings.Contains(out, tc.name) {
			t.Errorf("speech for %s should reference agent name: %s", tc.name, out)
		}
		sentences := strings.Count(out, "。")
		if sentences < 2 || sentences > 4 {
			t.Errorf("speech for %s has %d sentences, want 2-4: %s", tc.name, sentences, out)
		}
		if prev, ok := seen[out]; ok {
			t.Errorf("speech for %s duplicates speech for %s", tc.name, prev)
		}
		seen[out] = tc.name
	}

	t.Run("generic without hints", func(t *testing.T) {
		out := mockChat(t, ChatRequest{
			Kind: KindSpeech,
			Messages: []Message{
				{Role: "system", Content: "sys"},
				{Role: "user", Content: "Q1 版本上线计划"},
			},
		})
		if strings.TrimSpace(out) == "" {
			t.Fatal("generic speech should not be empty")
		}
		if !strings.Contains(out, "Q1 版本上线计划") {
			t.Errorf("generic speech should fall back to last user message: %s", out)
		}
	})

	t.Run("unknown kind defaults to speech", func(t *testing.T) {
		req := ChatRequest{
			Kind:  KindSpeech,
			Hints: RequestHints{Topic: "Q1 版本上线计划", PhaseKey: "frame", AgentName: "产品经理", AgentRole: "产品经理"},
		}
		want := mockChat(t, req)
		for _, kind := range []string{"", "unknown_kind"} {
			req.Kind = kind
			got := mockChat(t, req)
			if got != want {
				t.Errorf("kind %q output differs from speech output", kind)
			}
		}
	})
}

func TestMockSpeechVariesByPhase(t *testing.T) {
	seen := map[string]string{}
	phases := []string{"frame", "propose", "challenge", "converge"}
	for _, phaseKey := range phases {
		out := mockChat(t, ChatRequest{
			Kind: KindSpeech,
			Hints: RequestHints{
				Topic:     "Q1 版本上线计划",
				PhaseKey:  phaseKey,
				AgentName: "研发负责人",
				AgentRole: "研发负责人",
			},
		})
		if prev, ok := seen[out]; ok {
			t.Errorf("phase %s output duplicates phase %s", phaseKey, prev)
		}
		seen[out] = phaseKey
	}
}

func TestMockTool(t *testing.T) {
	out := mockChat(t, ChatRequest{
		Kind: KindTool,
		Hints: RequestHints{
			Topic:     "Q1 版本上线计划",
			PhaseKey:  "challenge",
			PhaseName: "风险与依赖",
			AgentName: "代码评审专家",
			AgentRole: "技术评估",
		},
	})
	if strings.TrimSpace(out) == "" {
		t.Fatal("tool opinion should not be empty")
	}
	for _, want := range []string{"代码评审专家", "风险与依赖", "Q1 版本上线计划"} {
		if !strings.Contains(out, want) {
			t.Errorf("tool opinion should contain %q: %s", want, out)
		}
	}
	sentences := strings.Count(out, "。")
	if sentences < 2 || sentences > 3 {
		t.Errorf("tool opinion has %d sentences, want 2-3: %s", sentences, out)
	}
	if !strings.HasPrefix(out, "作为") {
		t.Errorf("tool opinion should start with 作为: %s", out)
	}

	// 缺省 hints 也能输出确定性文本，并回退到 user 消息推导议题。
	fallback := mockChat(t, ChatRequest{
		Kind:     KindTool,
		Messages: []Message{{Role: "user", Content: "数据库连接超时"}},
	})
	if !strings.Contains(fallback, "数据库连接超时") {
		t.Errorf("fallback tool opinion should reference question/topic: %s", fallback)
	}
	if !strings.Contains(fallback, "工具智能体") {
		t.Errorf("fallback tool opinion should use default agent name: %s", fallback)
	}

	// 不同阶段输出不同。
	first := mockChat(t, ChatRequest{
		Kind:  KindTool,
		Hints: RequestHints{Topic: "Q1 版本上线计划", PhaseKey: "frame", AgentName: "代码评审专家", AgentRole: "技术评估"},
	})
	second := mockChat(t, ChatRequest{
		Kind:  KindTool,
		Hints: RequestHints{Topic: "Q1 版本上线计划", PhaseKey: "converge", AgentName: "代码评审专家", AgentRole: "技术评估"},
	})
	if first == second {
		t.Error("tool opinion should differ across phases")
	}

	// 确定性。
	client := NewMockClient()
	req := ChatRequest{
		Kind:  KindTool,
		Hints: RequestHints{Topic: "Q1 版本上线计划", PhaseKey: "propose", AgentName: "代码评审专家", AgentRole: "技术评估"},
	}
	base, err := client.Chat(context.Background(), req)
	if err != nil {
		t.Fatalf("Chat error: %v", err)
	}
	for i := 0; i < 3; i++ {
		next, err := client.Chat(context.Background(), req)
		if err != nil {
			t.Fatalf("Chat error: %v", err)
		}
		if next != base {
			t.Fatalf("Mock tool output is not deterministic")
		}
	}
}

func TestMockDeterministic(t *testing.T) {
	client := NewMockClient()
	req := ChatRequest{
		Kind: KindSummary,
		Hints: RequestHints{
			Topic:                "Q1 版本上线计划",
			ParticipantIDs:       []string{"a", "b", "c"},
			CompletionCheckItems: []string{"检查一", "检查二"},
		},
	}
	first, err := client.Chat(context.Background(), req)
	if err != nil {
		t.Fatalf("Chat error: %v", err)
	}
	for i := 0; i < 3; i++ {
		next, err := client.Chat(context.Background(), req)
		if err != nil {
			t.Fatalf("Chat error: %v", err)
		}
		if next != first {
			t.Fatalf("Mock output is not deterministic")
		}
	}
}

func TestMockChatStreamMatchesChat(t *testing.T) {
	req := ChatRequest{
		Kind: KindSummary,
		Hints: RequestHints{
			Topic:                "Q1 版本上线计划",
			ParticipantIDs:       []string{"a", "b"},
			CompletionCheckItems: []string{"目标与范围明确"},
		},
	}
	client := NewMockClient()

	full, err := client.Chat(context.Background(), req)
	if err != nil {
		t.Fatalf("Chat error: %v", err)
	}

	var deltas []string
	streamed, err := client.ChatStream(context.Background(), req, func(delta string) error {
		deltas = append(deltas, delta)
		return nil
	})
	if err != nil {
		t.Fatalf("ChatStream error: %v", err)
	}
	if streamed != full {
		t.Errorf("ChatStream result differs from Chat")
	}
	if strings.Join(deltas, "") != full {
		t.Errorf("joined deltas differ from full text")
	}
	if len(deltas) <= 1 {
		t.Errorf("expected multiple chunks, got %d", len(deltas))
	}
	for i, delta := range deltas {
		n := len([]rune(delta))
		if n == 0 || n > 10 {
			t.Errorf("delta[%d] rune len = %d, want 1-10", i, n)
		}
	}
}

func TestMockChatStreamOnDeltaError(t *testing.T) {
	req := ChatRequest{
		Kind:  KindSpeech,
		Hints: RequestHints{Topic: "Q1 版本上线计划", AgentName: "产品经理", AgentRole: "产品经理"},
	}
	client := NewMockClient()
	sentinel := errors.New("abort")
	calls := 0
	full, err := client.ChatStream(context.Background(), req, func(delta string) error {
		calls++
		if calls == 2 {
			return sentinel
		}
		return nil
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("err = %v, want sentinel", err)
	}
	if full != "" {
		t.Errorf("full = %q, want empty on onDelta error", full)
	}
	if calls != 2 {
		t.Errorf("calls = %d, want 2", calls)
	}
}

func TestMockContextCanceled(t *testing.T) {
	client := NewMockClient()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := client.Chat(ctx, ChatRequest{Kind: KindSpeech}); !errors.Is(err, context.Canceled) {
		t.Errorf("Chat err = %v, want context.Canceled", err)
	}
	if _, err := client.ChatStream(ctx, ChatRequest{Kind: KindSpeech}, func(string) error { return nil }); !errors.Is(err, context.Canceled) {
		t.Errorf("ChatStream err = %v, want context.Canceled", err)
	}
}
