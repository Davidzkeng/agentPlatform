package core

import (
	"context"
	"errors"
	"strings"
	"testing"

	"agentplatform/internal/llm"
	"agentplatform/internal/store"
)

// fakeLLM 是可编程的 LLM Client，用于协议路由与角色生成测试。
type fakeLLM struct {
	chatFn       func(ctx context.Context, req llm.ChatRequest) (string, error)
	streamFn     func(ctx context.Context, req llm.ChatRequest, onDelta func(string) error) (string, error)
	lastReq      llm.ChatRequest
	chatCallCnt  int
	streamCalled int
}

func (f *fakeLLM) Chat(ctx context.Context, req llm.ChatRequest) (string, error) {
	f.chatCallCnt++
	f.lastReq = req
	if f.chatFn != nil {
		return f.chatFn(ctx, req)
	}
	return "", errors.New("fake llm: chat not configured")
}

func (f *fakeLLM) ChatStream(ctx context.Context, req llm.ChatRequest, onDelta func(string) error) (string, error) {
	f.streamCalled++
	f.lastReq = req
	if f.streamFn != nil {
		return f.streamFn(ctx, req, onDelta)
	}
	return "", errors.New("fake llm: stream not configured")
}

func TestRouteProtocolKeywordFallbackWithNilClient(t *testing.T) {
	tests := []struct {
		name         string
		topic        string
		agenda       string
		wantProtocol string
	}{
		{name: "planning_计划", topic: "Q1 版本上线计划", wantProtocol: store.ProtocolPlanning},
		{name: "planning_排期", topic: "双十一活动排期", wantProtocol: store.ProtocolPlanning},
		{name: "planning_里程碑", topic: "重构项目里程碑评审", wantProtocol: store.ProtocolPlanning},
		{name: "problem_故障", topic: "线上支付服务故障复盘", wantProtocol: store.ProtocolProblemSolving},
		{name: "problem_报错", topic: "发布后接口报错分析", wantProtocol: store.ProtocolProblemSolving},
		{name: "problem_根因", topic: "定位内存泄漏根因", wantProtocol: store.ProtocolProblemSolving},
		{name: "problem_排查", topic: "数据库连接超时排查", wantProtocol: store.ProtocolProblemSolving},
		{name: "verification_验证", topic: "上线前配置验证", wantProtocol: store.ProtocolVerification},
		{name: "verification_规则", topic: "权限规则评审", wantProtocol: store.ProtocolVerification},
		{name: "verification_证据", topic: "关键主张的证据核对", wantProtocol: store.ProtocolVerification},
		{name: "verification_一致性", topic: "多端数据一致性核查", wantProtocol: store.ProtocolVerification},
		{name: "verification_检查", topic: "安全合规检查", wantProtocol: store.ProtocolVerification},
		{name: "decision_选型", topic: "消息队列选型", wantProtocol: store.ProtocolDecisionSelection},
		{name: "decision_对比", topic: "两套方案对比", wantProtocol: store.ProtocolDecisionSelection},
		{name: "decision_选择", topic: "最终技术路线选择", wantProtocol: store.ProtocolDecisionSelection},
		{name: "decision_决策", topic: "预算分配决策", wantProtocol: store.ProtocolDecisionSelection},
		{name: "default", topic: "团队周会", wantProtocol: store.ProtocolProblemSolving},
		{name: "agenda_keyword", topic: "团队周会", agenda: "讨论下季度排期与资源", wantProtocol: store.ProtocolPlanning},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			protocol, reason := RouteProtocol(context.Background(), nil, tc.topic, tc.agenda)
			if protocol != tc.wantProtocol {
				t.Errorf("protocol = %q, want %q", protocol, tc.wantProtocol)
			}
			if strings.TrimSpace(reason) == "" {
				t.Error("reason should not be empty")
			}
			if _, ok := GetProtocol(protocol); !ok {
				t.Errorf("returned protocol %q is not defined", protocol)
			}
		})
	}
}

func TestRouteProtocolUsesMockClient(t *testing.T) {
	protocol, reason := RouteProtocol(context.Background(), llm.NewMockClient(), "Q1 版本上线计划", "确认里程碑与负责人")
	if protocol != store.ProtocolPlanning {
		t.Errorf("protocol = %q, want planning", protocol)
	}
	if strings.TrimSpace(reason) == "" {
		t.Error("reason should not be empty")
	}
	if !strings.Contains(reason, "Q1 版本上线计划") {
		t.Errorf("reason should reference topic: %q", reason)
	}

	protocol, _ = RouteProtocol(context.Background(), llm.NewMockClient(), "团队周会", "")
	if protocol != store.ProtocolProblemSolving {
		t.Errorf("default protocol = %q, want problem_solving", protocol)
	}
}

func TestRouteProtocolValidLLMOutput(t *testing.T) {
	fake := &fakeLLM{chatFn: func(_ context.Context, _ llm.ChatRequest) (string, error) {
		return "```json\n{\"protocol\":\"verification\",\"reason\":\"需要逐条核验证据\"}\n```", nil
	}}
	protocol, reason := RouteProtocol(context.Background(), fake, "Q1 版本上线计划", "核验清单")
	if protocol != store.ProtocolVerification {
		t.Errorf("protocol = %q, want verification (LLM output should override keywords)", protocol)
	}
	if reason != "需要逐条核验证据" {
		t.Errorf("reason = %q, want LLM reason", reason)
	}
	if fake.lastReq.Kind != llm.KindRoute {
		t.Errorf("Kind = %q, want %q", fake.lastReq.Kind, llm.KindRoute)
	}
	if fake.lastReq.Hints.Topic != "Q1 版本上线计划" {
		t.Errorf("Hints.Topic = %q, want topic", fake.lastReq.Hints.Topic)
	}
	if len(fake.lastReq.Messages) < 2 {
		t.Fatalf("messages len = %d, want >= 2", len(fake.lastReq.Messages))
	}
	userPrompt := fake.lastReq.Messages[len(fake.lastReq.Messages)-1].Content
	for _, want := range []string{"Q1 版本上线计划", "核验清单", store.ProtocolPlanning, store.ProtocolProblemSolving, store.ProtocolVerification, store.ProtocolDecisionSelection} {
		if !strings.Contains(userPrompt, want) {
			t.Errorf("user prompt missing %q: %s", want, userPrompt)
		}
	}
}

func TestRouteProtocolLLMFailureFallsBackToKeywords(t *testing.T) {
	cases := []struct {
		name string
		fn   func(context.Context, llm.ChatRequest) (string, error)
	}{
		{name: "error", fn: func(context.Context, llm.ChatRequest) (string, error) { return "", errors.New("boom") }},
		{name: "invalid_json", fn: func(context.Context, llm.ChatRequest) (string, error) { return "not json", nil }},
		{name: "unknown_protocol", fn: func(context.Context, llm.ChatRequest) (string, error) {
			return `{"protocol":"unknown","reason":"x"}`, nil
		}},
		{name: "empty_reason", fn: func(context.Context, llm.ChatRequest) (string, error) {
			return `{"protocol":"planning","reason":"  "}`, nil
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeLLM{chatFn: tc.fn}
			protocol, reason := RouteProtocol(context.Background(), fake, "数据库连接超时排查", "")
			if protocol != store.ProtocolProblemSolving {
				t.Errorf("protocol = %q, want problem_solving from keyword fallback", protocol)
			}
			if strings.TrimSpace(reason) == "" {
				t.Error("fallback reason should not be empty")
			}
			if !strings.Contains(reason, "排查") {
				t.Errorf("fallback reason should mention matched keyword: %q", reason)
			}

			defaultProtocol, defaultReason := RouteProtocol(context.Background(), fake, "团队周会", "")
			if defaultProtocol != store.ProtocolProblemSolving {
				t.Errorf("default protocol = %q, want problem_solving", defaultProtocol)
			}
			if strings.TrimSpace(defaultReason) == "" {
				t.Error("default fallback reason should not be empty")
			}
		})
	}
}

func TestRouteProtocolCanceledContextFallsBack(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	fake := &fakeLLM{chatFn: func(ctx context.Context, _ llm.ChatRequest) (string, error) {
		return "", ctx.Err()
	}}
	protocol, reason := RouteProtocol(ctx, fake, "消息队列选型", "")
	if protocol != store.ProtocolDecisionSelection {
		t.Errorf("protocol = %q, want decision_selection", protocol)
	}
	if strings.TrimSpace(reason) == "" {
		t.Error("reason should not be empty")
	}
}
