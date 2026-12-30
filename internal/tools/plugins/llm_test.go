package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"agentplatform/internal/llm"
	"agentplatform/internal/tools"
)

type recordingLLM struct {
	mu    sync.Mutex
	reqs  []llm.ChatRequest
	reply string
	err   error
}

func (r *recordingLLM) Chat(ctx context.Context, req llm.ChatRequest) (string, error) {
	r.mu.Lock()
	r.reqs = append(r.reqs, req)
	r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if r.err != nil {
		return "", r.err
	}
	return r.reply, nil
}

func (r *recordingLLM) ChatStream(ctx context.Context, req llm.ChatRequest, onDelta func(string) error) (string, error) {
	out, err := r.Chat(ctx, req)
	if err != nil {
		return "", err
	}
	if onDelta != nil {
		if err := onDelta(out); err != nil {
			return "", err
		}
	}
	return out, nil
}

func (r *recordingLLM) lastRequest(t *testing.T) llm.ChatRequest {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.reqs) == 0 {
		t.Fatal("no LLM request recorded")
	}
	return r.reqs[len(r.reqs)-1]
}

func testConsultContext() tools.CallContext {
	return tools.CallContext{
		MeetingID:    "meeting-1",
		Topic:        "Q1 版本上线计划",
		Agenda:       "确定范围、排期与风险",
		Protocol:     "planning",
		PhaseKey:     "challenge",
		PhaseName:    "风险与依赖",
		Goal:         "识别上线风险与依赖",
		Instructions: "给出反例与缓释建议",
		Transcript: []tools.TranscriptEntry{
			{SenderType: "agent", SenderName: "产品经理", Role: "产品经理", Content: "建议先上线核心功能", PhaseKey: "challenge", Round: 1},
		},
		PriorArtifacts: []tools.PhaseArtifactSummary{
			{
				PhaseKey:         "frame",
				PhaseName:        "目标与约束",
				Summary:          "确定 Q1 上线目标",
				KeyFindings:      []string{"范围可控"},
				Decisions:        []string{"分两期交付"},
				UnresolvedIssues: []string{"预算待确认"},
			},
		},
		UnresolvedIssues: []string{"排期依赖第三方团队"},
	}
}

func testConsultSpec() tools.AgentSpec {
	return tools.AgentSpec{
		AgentID:          "agent-1",
		Name:             "架构顾问",
		Role:             "外部架构工具",
		Responsibilities: "评估技术架构与风险",
		SystemPrompt:     "你是资深架构师，回答精炼。",
		ToolType:         ToolTypeLLM,
		ToolConfig:       json.RawMessage("{}"),
		Model:            "gpt-4o-mini",
		Temperature:      0.4,
	}
}

func TestLLMPluginDescriptorAndValidateConfig(t *testing.T) {
	p := NewLLMPlugin(llm.NewMockClient())
	d := p.Descriptor()
	if d.Type != "llm" || d.Label != "平台模型" || !d.Builtin {
		t.Fatalf("descriptor mismatch: %+v", d)
	}
	if strings.TrimSpace(d.Description) == "" {
		t.Error("description should not be empty")
	}
	if len(d.ConfigFields) != 0 {
		t.Errorf("llm configFields = %+v, want empty", d.ConfigFields)
	}
	if string(d.DefaultConfig) != "{}" {
		t.Errorf("llm defaultConfig = %s, want {}", d.DefaultConfig)
	}
	if len(d.Capabilities) != 1 || d.Capabilities[0].Name != "consult" {
		t.Fatalf("capabilities = %+v", d.Capabilities)
	}
	schema := d.Capabilities[0].InputSchema
	if schema["type"] != "object" {
		t.Errorf("consult schema type = %v", schema["type"])
	}
	props, ok := schema["properties"].(map[string]any)
	if !ok || props["question"] == nil {
		t.Errorf("consult schema properties = %+v", schema["properties"])
	}
	required, ok := schema["required"].([]string)
	if !ok || len(required) != 1 || required[0] != "question" {
		t.Errorf("consult schema required = %+v", schema["required"])
	}

	for _, raw := range []string{"", "  ", "{}", " { } "} {
		normalized, err := p.ValidateConfig(json.RawMessage(raw))
		if err != nil {
			t.Errorf("ValidateConfig(%q) error: %v", raw, err)
			continue
		}
		if string(normalized) != "{}" {
			t.Errorf("ValidateConfig(%q) = %s, want {}", raw, normalized)
		}
	}
	for _, raw := range []string{`{"model":"gpt-4o"}`, `[]`, `"x"`, `null`, `{} {}`} {
		if _, err := p.ValidateConfig(json.RawMessage(raw)); err == nil {
			t.Errorf("ValidateConfig(%s) should fail", raw)
		}
	}
	if _, err := p.ValidateConfig(nil); err != nil {
		t.Errorf("ValidateConfig(nil) should pass: %v", err)
	}
}

func TestLLMPluginBuildNilClient(t *testing.T) {
	p := NewLLMPlugin(nil)
	if _, err := p.Build(testConsultSpec()); err == nil {
		t.Fatal("Build with nil client should fail")
	}
}

func TestLLMPluginInvokeConsult(t *testing.T) {
	rec := &recordingLLM{reply: "  建议分两期上线并预留回滚方案。  "}
	p := NewLLMPlugin(rec)
	spec := testConsultSpec()
	tool, err := p.Build(spec)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	caps := tool.Capabilities()
	if len(caps) != 1 || caps[0].Name != "consult" {
		t.Fatalf("Capabilities = %+v", caps)
	}

	res, err := tool.Invoke(context.Background(), tools.Invocation{
		Capability: "consult",
		Arguments:  json.RawMessage(`{"question":"上线前最需要关注哪些风险？"}`),
		Agent:      spec,
		Context:    testConsultContext(),
	})
	if err != nil {
		t.Fatalf("Invoke: %v", err)
	}
	if res.Text != "建议分两期上线并预留回滚方案。" {
		t.Fatalf("result text should be trimmed: %q", res.Text)
	}

	req := rec.lastRequest(t)
	if req.Kind != llm.KindTool {
		t.Errorf("Kind = %q, want %q", req.Kind, llm.KindTool)
	}
	if req.Model != "gpt-4o-mini" {
		t.Errorf("Model = %q, want gpt-4o-mini", req.Model)
	}
	if req.Temperature != 0.4 {
		t.Errorf("Temperature = %v, want 0.4", req.Temperature)
	}
	if req.Hints.Topic != "Q1 版本上线计划" || req.Hints.PhaseKey != "challenge" ||
		req.Hints.PhaseName != "风险与依赖" || req.Hints.AgentName != "架构顾问" || req.Hints.AgentRole != "外部架构工具" {
		t.Errorf("Hints = %+v", req.Hints)
	}
	if len(req.Messages) != 2 || req.Messages[0].Role != "system" || req.Messages[1].Role != "user" {
		t.Fatalf("Messages = %+v", req.Messages)
	}
	system := req.Messages[0].Content
	for _, want := range []string{"架构顾问", "外部架构工具", "评估技术架构与风险", "你是资深架构师，回答精炼。"} {
		if !strings.Contains(system, want) {
			t.Errorf("system prompt should contain %q: %s", want, system)
		}
	}
	user := req.Messages[1].Content
	for _, want := range []string{
		"上线前最需要关注哪些风险？",
		"Q1 版本上线计划",
		"确定范围、排期与风险",
		"planning",
		"风险与依赖",
		"challenge",
		"识别上线风险与依赖",
		"给出反例与缓释建议",
		"建议先上线核心功能",
		"确定 Q1 上线目标",
		"范围可控",
		"分两期交付",
		"预算待确认",
		"排期依赖第三方团队",
	} {
		if !strings.Contains(user, want) {
			t.Errorf("user prompt should contain %q: %s", want, user)
		}
	}
}

func TestLLMPluginInvokeFallsBackToBuiltSpec(t *testing.T) {
	rec := &recordingLLM{reply: "ok"}
	p := NewLLMPlugin(rec)
	spec := testConsultSpec()
	tool, err := p.Build(spec)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	// Invocation 不携带 Agent 时仍使用 Build 时的 spec。
	if _, err := tool.Invoke(context.Background(), tools.Invocation{
		Capability: "consult",
		Arguments:  json.RawMessage(`{"question":"Q?"}`),
		Context:    tools.CallContext{Topic: "T"},
	}); err != nil {
		t.Fatalf("Invoke: %v", err)
	}
	req := rec.lastRequest(t)
	if req.Model != spec.Model || req.Temperature != spec.Temperature || req.Hints.AgentName != spec.Name {
		t.Fatalf("fallback spec not applied: %+v", req)
	}
	if !strings.Contains(req.Messages[0].Content, spec.SystemPrompt) {
		t.Errorf("system prompt missing spec prompt: %s", req.Messages[0].Content)
	}
}

func TestLLMPluginInvokeErrors(t *testing.T) {
	rec := &recordingLLM{reply: "   "}
	p := NewLLMPlugin(rec)
	spec := testConsultSpec()
	tool, err := p.Build(spec)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	cases := []struct {
		name string
		req  tools.Invocation
	}{
		{"unsupported capability", tools.Invocation{Capability: "other", Arguments: json.RawMessage(`{"question":"q"}`)}},
		{"missing arguments", tools.Invocation{Capability: "consult"}},
		{"empty arguments object", tools.Invocation{Capability: "consult", Arguments: json.RawMessage(`{}`)}},
		{"blank question", tools.Invocation{Capability: "consult", Arguments: json.RawMessage(`{"question":"  "}`)}},
		{"invalid arguments JSON", tools.Invocation{Capability: "consult", Arguments: json.RawMessage(`not-json`)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := tool.Invoke(context.Background(), tc.req); err == nil {
				t.Fatal("Invoke should fail")
			}
		})
	}

	// 空响应内容返回错误。
	if _, err := tool.Invoke(context.Background(), tools.Invocation{
		Capability: "consult",
		Arguments:  json.RawMessage(`{"question":"q"}`),
	}); err == nil || !strings.Contains(err.Error(), "为空") {
		t.Fatalf("empty reply err = %v, want 为空", err)
	}

	// 客户端错误透传。
	sentinel := errors.New("boom")
	rec.err = sentinel
	if _, err := tool.Invoke(context.Background(), tools.Invocation{
		Capability: "consult",
		Arguments:  json.RawMessage(`{"question":"q"}`),
	}); !errors.Is(err, sentinel) {
		t.Fatalf("client error should be wrapped: %v", err)
	}
}

func TestLLMPluginWithMockClient(t *testing.T) {
	p := NewLLMPlugin(llm.NewMockClient())
	spec := testConsultSpec()
	tool, err := p.Build(spec)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	res, err := tool.Invoke(context.Background(), tools.Invocation{
		Capability: "consult",
		Arguments:  json.RawMessage(`{"question":"如何评估风险？"}`),
		Agent:      spec,
		Context:    testConsultContext(),
	})
	if err != nil {
		t.Fatalf("Invoke: %v", err)
	}
	for _, want := range []string{"架构顾问", "Q1 版本上线计划", "风险与依赖"} {
		if !strings.Contains(res.Text, want) {
			t.Errorf("mock tool output should contain %q: %s", want, res.Text)
		}
	}
	if n := strings.Count(res.Text, "。"); n < 2 || n > 3 {
		t.Errorf("mock tool output sentence count = %d, want 2-3: %s", n, res.Text)
	}
}
