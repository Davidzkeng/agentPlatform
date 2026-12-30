package core

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"agentplatform/internal/llm"
	"agentplatform/internal/store"
)

func assertValidRoles(t *testing.T, roles []GeneratedRole, wantCount int) {
	t.Helper()
	if len(roles) != wantCount {
		t.Fatalf("roles len = %d, want %d", len(roles), wantCount)
	}
	for i, r := range roles {
		if strings.TrimSpace(r.Name) == "" || strings.TrimSpace(r.Role) == "" ||
			strings.TrimSpace(r.Responsibilities) == "" || strings.TrimSpace(r.SystemPrompt) == "" {
			t.Errorf("role[%d] has empty field: %+v", i, r)
		}
	}
}

func TestGenerateRolesClampsCount(t *testing.T) {
	tests := []struct {
		in   int
		want int
	}{
		{in: -3, want: 2},
		{in: 0, want: 2},
		{in: 1, want: 2},
		{in: 2, want: 2},
		{in: 4, want: 4},
		{in: 8, want: 8},
		{in: 9, want: 8},
		{in: 50, want: 8},
	}
	for _, tc := range tests {
		t.Run(fmt.Sprintf("count_%d", tc.in), func(t *testing.T) {
			roles := GenerateRoles(context.Background(), nil, store.ProtocolPlanning, "Q1 版本上线计划", "", tc.in)
			assertValidRoles(t, roles, tc.want)
			if roles[0].Name != roleTemplates[0].Name {
				t.Errorf("first role name = %q, want %q", roles[0].Name, roleTemplates[0].Name)
			}
		})
	}
}

func TestGenerateRolesWithMockClient(t *testing.T) {
	client := llm.NewMockClient()
	for _, count := range []int{2, 4, 6, 8} {
		roles := GenerateRoles(context.Background(), client, store.ProtocolProblemSolving, "线上故障排查", "定位根因", count)
		assertValidRoles(t, roles, count)
		if roles[0].Name != roleTemplates[0].Name {
			t.Errorf("count=%d first role = %q, want %q", count, roles[0].Name, roleTemplates[0].Name)
		}
	}
}

func TestGenerateRolesWithValidLLMOutput(t *testing.T) {
	fake := &fakeLLM{chatFn: func(_ context.Context, _ llm.ChatRequest) (string, error) {
		return "```json\n{\"roles\":[" +
			`{"name":" 甲 ","role":" 角色甲 ","responsibilities":" 职责甲 ","systemPrompt":" 提示甲 "},` +
			`{"name":"乙","role":"角色乙","responsibilities":"职责乙","systemPrompt":"提示乙"}` +
			"]}\n```", nil
	}}
	roles := GenerateRoles(context.Background(), fake, store.ProtocolVerification, "配置核验", "逐条检查", 2)
	assertValidRoles(t, roles, 2)
	if roles[0].Name != "甲" || roles[0].Role != "角色甲" || roles[0].Responsibilities != "职责甲" || roles[0].SystemPrompt != "提示甲" {
		t.Errorf("roles[0] should be trimmed: %+v", roles[0])
	}
	if roles[1].Name != "乙" {
		t.Errorf("roles[1].Name = %q, want 乙", roles[1].Name)
	}

	if fake.lastReq.Kind != llm.KindRoles {
		t.Errorf("Kind = %q, want %q", fake.lastReq.Kind, llm.KindRoles)
	}
	if fake.lastReq.Hints.RoleCount != 2 {
		t.Errorf("Hints.RoleCount = %d, want 2", fake.lastReq.Hints.RoleCount)
	}
	if fake.lastReq.Hints.Topic != "配置核验" {
		t.Errorf("Hints.Topic = %q, want 配置核验", fake.lastReq.Hints.Topic)
	}
	userPrompt := fake.lastReq.Messages[len(fake.lastReq.Messages)-1].Content
	for _, want := range []string{store.ProtocolVerification, "配置核验", "逐条检查", "角色数量：2"} {
		if !strings.Contains(userPrompt, want) {
			t.Errorf("user prompt missing %q: %s", want, userPrompt)
		}
	}
}

func TestGenerateRolesFallbackOnInvalidLLMOutput(t *testing.T) {
	tests := []struct {
		name string
		fn   func(context.Context, llm.ChatRequest) (string, error)
	}{
		{name: "error", fn: func(context.Context, llm.ChatRequest) (string, error) {
			return "", errors.New("boom")
		}},
		{name: "invalid_json", fn: func(context.Context, llm.ChatRequest) (string, error) {
			return "not json", nil
		}},
		{name: "wrong_count", fn: func(context.Context, llm.ChatRequest) (string, error) {
			return `{"roles":[{"name":"甲","role":"r","responsibilities":"d","systemPrompt":"p"}]}`, nil
		}},
		{name: "empty_field", fn: func(context.Context, llm.ChatRequest) (string, error) {
			return `{"roles":[` +
				`{"name":"甲","role":"r","responsibilities":"d","systemPrompt":"p"},` +
				`{"name":"乙","role":"r","responsibilities":"","systemPrompt":"p"}` +
				`]}`, nil
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeLLM{chatFn: tc.fn}
			roles := GenerateRoles(context.Background(), fake, store.ProtocolPlanning, "Q1 版本上线计划", "", 2)
			assertValidRoles(t, roles, 2)
			if roles[0].Name != roleTemplates[0].Name || roles[1].Name != roleTemplates[1].Name {
				t.Errorf("fallback roles mismatch: %+v", roles)
			}
		})
	}
}

func TestGenerateRolesCanceledContextFallsBack(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	fake := &fakeLLM{chatFn: func(ctx context.Context, _ llm.ChatRequest) (string, error) {
		return "", ctx.Err()
	}}
	roles := GenerateRoles(ctx, fake, store.ProtocolDecisionSelection, "选型决策", "", 5)
	assertValidRoles(t, roles, 5)
	for i, r := range roles {
		if r.Name != roleTemplates[i].Name {
			t.Errorf("role[%d].Name = %q, want %q", i, r.Name, roleTemplates[i].Name)
		}
	}
}
