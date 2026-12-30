package llm

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestMockChatWithToolsTriggerByKeyword(t *testing.T) {
	client := NewMockClient()
	req := ChatRequest{
		Kind:  KindSpeech,
		Tools: testConsultToolSpecs(),
		Hints: RequestHints{Topic: "请专家评估技术风险", PhaseKey: "challenge", AgentName: "产品经理", AgentRole: "产品经理"},
		Messages: []Message{
			{Role: "system", Content: "sys"},
			{Role: "user", Content: "会议议题：请专家评估技术风险\n请发言"},
		},
	}
	var deltas []string
	turn, err := client.ChatWithTools(context.Background(), req, func(delta string) error {
		deltas = append(deltas, delta)
		return nil
	})
	if err != nil {
		t.Fatalf("ChatWithTools error: %v", err)
	}
	if turn.FinishReason != "tool_calls" || turn.Content != "" {
		t.Fatalf("turn mismatch: %+v", turn)
	}
	if len(turn.ToolCalls) != 1 {
		t.Fatalf("toolCalls len = %d, want 1", len(turn.ToolCalls))
	}
	call := turn.ToolCalls[0]
	if call.ID != "call_mock_1" || call.Name != "tool_0_consult" {
		t.Errorf("tool call meta mismatch: %+v", call)
	}
	var args map[string]string
	if err := json.Unmarshal([]byte(call.Arguments), &args); err != nil {
		t.Fatalf("decode arguments %q: %v", call.Arguments, err)
	}
	if args["question"] != "请专家评估技术风险" {
		t.Errorf("question = %q, want topic", args["question"])
	}
	if len(deltas) != 0 {
		t.Errorf("tool call turn should not emit content deltas: %v", deltas)
	}
}

func TestMockChatWithToolsTriggerCases(t *testing.T) {
	client := NewMockClient()

	t.Run("tool name in content", func(t *testing.T) {
		turn, err := client.ChatWithTools(context.Background(), ChatRequest{
			Kind:  KindSpeech,
			Tools: testConsultToolSpecs(),
			Messages: []Message{
				{Role: "user", Content: "请调用 tool_1_get_status 查看状态"},
			},
		}, nil)
		if err != nil {
			t.Fatalf("error: %v", err)
		}
		if len(turn.ToolCalls) != 1 || turn.ToolCalls[0].Name != "tool_1_get_status" {
			t.Fatalf("tool call = %+v", turn.ToolCalls)
		}
		if turn.ToolCalls[0].Arguments != "{}" {
			t.Errorf("non-question tool arguments = %q, want {}", turn.ToolCalls[0].Arguments)
		}
	})

	t.Run("keyword in content picks first tool", func(t *testing.T) {
		turn, err := client.ChatWithTools(context.Background(), ChatRequest{
			Kind:  KindSpeech,
			Tools: testConsultToolSpecs(),
			Messages: []Message{
				{Role: "user", Content: "请咨询一下意见"},
			},
		}, nil)
		if err != nil {
			t.Fatalf("error: %v", err)
		}
		if len(turn.ToolCalls) != 1 || turn.ToolCalls[0].Name != "tool_0_consult" {
			t.Fatalf("keyword should pick first matching tool: %+v", turn.ToolCalls)
		}
	})

	t.Run("tool display name in content", func(t *testing.T) {
		turn, err := client.ChatWithTools(context.Background(), ChatRequest{
			Kind:  KindSpeech,
			Tools: testConsultToolSpecs(),
			Messages: []Message{
				{Role: "user", Content: "请机器人帮忙检查"},
			},
		}, nil)
		if err != nil {
			t.Fatalf("error: %v", err)
		}
		if len(turn.ToolCalls) != 1 || turn.ToolCalls[0].Name != "tool_1_get_status" {
			t.Fatalf("display name should match second tool: %+v", turn.ToolCalls)
		}
	})

	t.Run("fallback question from last user message when no topic hint", func(t *testing.T) {
		turn, err := client.ChatWithTools(context.Background(), ChatRequest{
			Kind:  KindSpeech,
			Tools: testConsultToolSpecs(),
			Messages: []Message{
				{Role: "user", Content: "请专家评估数据库迁移风险"},
			},
		}, nil)
		if err != nil {
			t.Fatalf("error: %v", err)
		}
		if len(turn.ToolCalls) != 1 {
			t.Fatalf("toolCalls = %+v", turn.ToolCalls)
		}
		var args map[string]string
		if err := json.Unmarshal([]byte(turn.ToolCalls[0].Arguments), &args); err != nil {
			t.Fatalf("decode args: %v", err)
		}
		if !strings.Contains(args["question"], "数据库迁移风险") {
			t.Errorf("question fallback = %q", args["question"])
		}
	})

	t.Run("keyword triggers first tool even when first has no question param", func(t *testing.T) {
		tools := []ToolSpec{{
			Name:        "tool_0_status",
			Description: "工具：机器人（运维）。获取状态。",
			Parameters:  map[string]any{"type": "object", "properties": map[string]any{"id": map[string]any{"type": "string"}}},
		}}
		turn, err := client.ChatWithTools(context.Background(), ChatRequest{
			Kind:     KindSpeech,
			Tools:    tools,
			Messages: []Message{{Role: "user", Content: "请专家看看"}},
		}, nil)
		if err != nil {
			t.Fatalf("error: %v", err)
		}
		if len(turn.ToolCalls) != 1 || turn.ToolCalls[0].Name != "tool_0_status" || turn.ToolCalls[0].Arguments != "{}" {
			t.Fatalf("tool call mismatch: %+v", turn.ToolCalls)
		}
	})
}

func TestMockChatWithToolsNoTriggerFallsBackToSpeech(t *testing.T) {
	client := NewMockClient()
	req := ChatRequest{
		Kind:  KindSpeech,
		Tools: testConsultToolSpecs(),
		Hints: RequestHints{Topic: "Q1 版本上线计划", PhaseKey: "propose", AgentName: "产品经理", AgentRole: "产品经理"},
		Messages: []Message{
			{Role: "system", Content: "sys"},
			{Role: "user", Content: "会议议题：Q1 版本上线计划"},
		},
	}
	var deltas []string
	turn, err := client.ChatWithTools(context.Background(), req, func(delta string) error {
		deltas = append(deltas, delta)
		return nil
	})
	if err != nil {
		t.Fatalf("ChatWithTools error: %v", err)
	}
	want, err := client.Chat(context.Background(), req)
	if err != nil {
		t.Fatalf("Chat error: %v", err)
	}
	if turn.Content != want || turn.FinishReason != "stop" || len(turn.ToolCalls) != 0 {
		t.Fatalf("fallback turn mismatch: %+v (want %q)", turn, want)
	}
	if strings.Join(deltas, "") != want {
		t.Errorf("deltas joined = %q, want %q", strings.Join(deltas, ""), want)
	}
}

func TestMockChatWithToolsToolResult(t *testing.T) {
	client := NewMockClient()
	longResult := strings.Repeat("意见", 100)
	req := ChatRequest{
		Kind:  KindSpeech,
		Tools: testConsultToolSpecs(),
		Messages: []Message{
			{Role: "user", Content: "请专家评估技术风险"},
			{Role: "assistant", Content: "", ToolCalls: []ToolCall{{ID: "call_mock_1", Name: "tool_0_consult", Arguments: `{"question":"q"}`}}},
			{Role: "tool", ToolCallID: "call_mock_1", Content: longResult},
		},
	}
	var deltas []string
	turn, err := client.ChatWithTools(context.Background(), req, func(delta string) error {
		deltas = append(deltas, delta)
		return nil
	})
	if err != nil {
		t.Fatalf("ChatWithTools error: %v", err)
	}
	if turn.FinishReason != "stop" || len(turn.ToolCalls) != 0 {
		t.Fatalf("turn mismatch: %+v", turn)
	}
	want := "结合工具意见：" + string([]rune(longResult)[:120]) + "..."
	if turn.Content != want {
		t.Errorf("content = %q, want %q", turn.Content, want)
	}
	if strings.Join(deltas, "") != want {
		t.Errorf("deltas joined mismatch")
	}
}

func TestMockChatWithToolsNoToolsMatchesChatStream(t *testing.T) {
	client := NewMockClient()
	req := ChatRequest{
		Kind:  KindSpeech,
		Hints: RequestHints{Topic: "Q1 版本上线计划", PhaseKey: "frame", AgentName: "研发负责人", AgentRole: "研发负责人"},
		Messages: []Message{
			{Role: "system", Content: "sys"},
			{Role: "user", Content: "请发言"},
		},
	}
	var streamDeltas []string
	streamed, err := client.ChatStream(context.Background(), req, func(delta string) error {
		streamDeltas = append(streamDeltas, delta)
		return nil
	})
	if err != nil {
		t.Fatalf("ChatStream: %v", err)
	}
	var toolDeltas []string
	turn, err := client.ChatWithTools(context.Background(), req, func(delta string) error {
		toolDeltas = append(toolDeltas, delta)
		return nil
	})
	if err != nil {
		t.Fatalf("ChatWithTools: %v", err)
	}
	if turn.Content != streamed || turn.FinishReason != "stop" || len(turn.ToolCalls) != 0 {
		t.Errorf("no-tools ChatWithTools differs from ChatStream: %+v vs %q", turn, streamed)
	}
	if strings.Join(toolDeltas, "") != strings.Join(streamDeltas, "") {
		t.Errorf("deltas differ: %v vs %v", toolDeltas, streamDeltas)
	}

	// 即使最后一条为 tool，无 Tools 时也保持原 ChatStream 行为。
	req.Messages = append(req.Messages, Message{Role: "tool", ToolCallID: "call_1", Content: "工具结果"})
	want, err := client.Chat(context.Background(), req)
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	turn, err = client.ChatWithTools(context.Background(), req, nil)
	if err != nil {
		t.Fatalf("ChatWithTools no tools tool-last: %v", err)
	}
	if turn.Content != want || len(turn.ToolCalls) != 0 {
		t.Errorf("no-tools tool-last fallback = %+v, want %q", turn, want)
	}
}

func TestMockChatWithToolsContextCanceledAndDeltaError(t *testing.T) {
	client := NewMockClient()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.ChatWithTools(ctx, ChatRequest{Kind: KindSpeech, Tools: testConsultToolSpecs()}, nil); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled err = %v, want context.Canceled", err)
	}

	sentinel := errors.New("abort")
	calls := 0
	_, err := client.ChatWithTools(context.Background(), ChatRequest{
		Kind:  KindSpeech,
		Tools: testConsultToolSpecs(),
		Messages: []Message{
			{Role: "tool", Content: "结果"},
		},
	}, func(delta string) error {
		calls++
		if calls == 2 {
			return sentinel
		}
		return nil
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("err = %v, want sentinel", err)
	}
	if calls != 2 {
		t.Errorf("calls = %d, want 2", calls)
	}
}
