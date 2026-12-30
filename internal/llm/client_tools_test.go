package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func testConsultToolSpecs() []ToolSpec {
	return []ToolSpec{
		{
			Name:        "tool_0_consult",
			Description: "工具：代码评审专家（技术评估）。向工具智能体咨询问题。",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"question": map[string]any{"type": "string"},
				},
				"required": []string{"question"},
			},
		},
		{
			Name:        "tool_1_get_status",
			Description: "工具：机器人（运维）。获取机器人状态。",
			Parameters:  map[string]any{"type": "object", "properties": map[string]any{}},
		},
	}
}

func TestOpenAIClientChatWithToolsNonStream(t *testing.T) {
	var gotBody map[string]json.RawMessage
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotBody = decodeBody(t, r)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"call_1","type":"function","function":{"name":"tool_0_consult","arguments":"{\"question\":\"q\"}"}}]},"finish_reason":"tool_calls"}]}`)
	}))
	defer srv.Close()

	c := NewOpenAIClient(srv.URL+"/v1", "sk-test", "gpt-default", 5*time.Second)
	turn, err := c.ChatWithTools(context.Background(), ChatRequest{
		Messages: []Message{
			{Role: "system", Content: "sys"},
			{Role: "user", Content: "hi"},
			{Role: "assistant", Content: "", ToolCalls: []ToolCall{{ID: "call_1", Name: "tool_0_consult", Arguments: `{"question":"q"}`}}},
			{Role: "tool", Content: "result", ToolCallID: "call_1"},
		},
		Kind:  KindSpeech,
		Tools: testConsultToolSpecs(),
	}, nil)
	if err != nil {
		t.Fatalf("ChatWithTools returned error: %v", err)
	}
	if turn.Content != "" || turn.FinishReason != "tool_calls" {
		t.Fatalf("turn meta mismatch: %+v", turn)
	}
	if len(turn.ToolCalls) != 1 || turn.ToolCalls[0].ID != "call_1" ||
		turn.ToolCalls[0].Name != "tool_0_consult" || turn.ToolCalls[0].Arguments != `{"question":"q"}` {
		t.Fatalf("turn tool calls mismatch: %+v", turn.ToolCalls)
	}

	assertOnlyAllowedKeys(t, gotBody)
	streamRaw, ok := gotBody["stream"]
	if !ok {
		t.Fatal("missing stream field")
	}
	var stream bool
	_ = json.Unmarshal(streamRaw, &stream)
	if stream {
		t.Error("stream = true, want false for onDelta nil")
	}

	toolsRaw, ok := gotBody["tools"]
	if !ok {
		t.Fatal("request body missing tools")
	}
	var tools []struct {
		Type     string `json:"type"`
		Function struct {
			Name        string         `json:"name"`
			Description string         `json:"description"`
			Parameters  map[string]any `json:"parameters"`
		} `json:"function"`
	}
	if err := json.Unmarshal(toolsRaw, &tools); err != nil {
		t.Fatalf("decode tools: %v (%s)", err, toolsRaw)
	}
	if len(tools) != 2 || tools[0].Type != "function" || tools[0].Function.Name != "tool_0_consult" ||
		tools[0].Function.Description == "" {
		t.Fatalf("tools payload mismatch: %+v", tools)
	}
	props, _ := tools[0].Function.Parameters["properties"].(map[string]any)
	if _, ok := props["question"]; !ok {
		t.Errorf("tools[0].parameters.properties missing question: %+v", tools[0].Function.Parameters)
	}

	var messages []rawWireMessage
	if err := json.Unmarshal(gotBody["messages"], &messages); err != nil {
		t.Fatalf("decode messages: %v", err)
	}
	if len(messages) != 4 {
		t.Fatalf("messages len = %d, want 4", len(messages))
	}
	if messages[0].Role != "system" || messages[0].Content != "sys" || len(messages[0].extraKeys()) != 0 {
		t.Errorf("system message should only have role/content: %+v", messages[0])
	}
	if messages[1].Role != "user" || messages[1].Content != "hi" || len(messages[1].extraKeys()) != 0 {
		t.Errorf("user message should only have role/content: %+v", messages[1])
	}
	if messages[2].Role != "assistant" || len(messages[2].ToolCalls) != 1 {
		t.Fatalf("assistant message missing tool_calls: %+v", messages[2])
	}
	if messages[2].ToolCalls[0].ID != "call_1" || messages[2].ToolCalls[0].Type != "function" ||
		messages[2].ToolCalls[0].Function.Name != "tool_0_consult" ||
		messages[2].ToolCalls[0].Function.Arguments != `{"question":"q"}` {
		t.Errorf("assistant tool_call payload mismatch: %+v", messages[2].ToolCalls[0])
	}
	if messages[3].Role != "tool" || messages[3].ToolCallID != "call_1" || messages[3].Content != "result" {
		t.Errorf("tool message mismatch: %+v", messages[3])
	}
}

type rawWireMessage struct {
	Role       string             `json:"role"`
	Content    string             `json:"content"`
	ToolCallID string             `json:"tool_call_id"`
	ToolCalls  []chatWireToolCall `json:"tool_calls"`
}

func (m rawWireMessage) extraKeys() []string {
	var keys []string
	if m.ToolCallID != "" {
		keys = append(keys, "tool_call_id")
	}
	if len(m.ToolCalls) > 0 {
		keys = append(keys, "tool_calls")
	}
	return keys
}

func TestOpenAIClientChatWithToolsStreamMultiToolDelta(t *testing.T) {
	var gotBody map[string]json.RawMessage
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotBody = decodeBody(t, r)
		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		lines := []string{
			": keep-alive",
			`data: {"choices":[{"delta":{"content":"先"}}]}`,
			`data: {"choices":[{"delta":{"content":"看"}}]}`,
			`data: {"choices":[{"delta":{"tool_calls":[{"index":1,"id":"call_b","type":"function","function":{"name":"tool_1_get_status","arguments":"{\"a\":"}}]}}]}`,
			`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"tool_0_consult","arguments":"{\"question\":"}}]}}]}`,
			`data: {"choices":[{"delta":{"tool_calls":[{"index":1,"function":{"arguments":"1}"}}]}}]}`,
			`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"q\"}"}}]}}]}`,
			`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
			"data: [DONE]",
		}
		for _, line := range lines {
			_, _ = io.WriteString(w, line+"\n\n")
			flusher.Flush()
		}
	}))
	defer srv.Close()

	c := NewOpenAIClient(srv.URL, "sk-test", "gpt-default", 5*time.Second)
	var deltas []string
	turn, err := c.ChatWithTools(context.Background(), ChatRequest{
		Messages: []Message{{Role: "user", Content: "hi"}},
		Tools:    testConsultToolSpecs(),
	}, func(delta string) error {
		deltas = append(deltas, delta)
		return nil
	})
	if err != nil {
		t.Fatalf("ChatWithTools stream error: %v", err)
	}
	if turn.Content != "先看" || strings.Join(deltas, "") != "先看" || len(deltas) != 2 {
		t.Errorf("content/deltas mismatch: content=%q deltas=%v", turn.Content, deltas)
	}
	if turn.FinishReason != "tool_calls" {
		t.Errorf("finishReason = %q, want tool_calls", turn.FinishReason)
	}
	if len(turn.ToolCalls) != 2 {
		t.Fatalf("tool calls len = %d, want 2", len(turn.ToolCalls))
	}
	if turn.ToolCalls[0].ID != "call_a" || turn.ToolCalls[0].Name != "tool_0_consult" || turn.ToolCalls[0].Arguments != `{"question":"q"}` {
		t.Errorf("toolCalls[0] mismatch: %+v", turn.ToolCalls[0])
	}
	if turn.ToolCalls[1].ID != "call_b" || turn.ToolCalls[1].Name != "tool_1_get_status" || turn.ToolCalls[1].Arguments != `{"a":1}` {
		t.Errorf("toolCalls[1] mismatch: %+v", turn.ToolCalls[1])
	}

	assertOnlyAllowedKeys(t, gotBody)
	if _, ok := gotBody["tools"]; !ok {
		t.Error("streaming request body missing tools")
	}
	var stream bool
	_ = json.Unmarshal(gotBody["stream"], &stream)
	if !stream {
		t.Error("stream = false, want true when onDelta non-nil")
	}
}

func TestOpenAIClientChatWithToolsStreamOnDeltaError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		for i := 0; i < 10; i++ {
			_, _ = fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":\"c%d\"}}]}\n\n", i)
			flusher.Flush()
		}
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	sentinel := errors.New("stop now")
	c := NewOpenAIClient(srv.URL, "sk-test", "gpt-default", 5*time.Second)
	calls := 0
	turn, err := c.ChatWithTools(context.Background(), ChatRequest{
		Messages: []Message{{Role: "user", Content: "hi"}},
		Tools:    testConsultToolSpecs(),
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
	if turn.Content != "" || len(turn.ToolCalls) != 0 {
		t.Errorf("turn should be zero on onDelta error: %+v", turn)
	}
	if calls != 2 {
		t.Errorf("calls = %d, want 2", calls)
	}
}

func TestOpenAIClientChatWithToolsErrors(t *testing.T) {
	t.Run("empty base url", func(t *testing.T) {
		c := NewOpenAIClient("", "sk-test", "gpt-default", 5*time.Second)
		if _, err := c.ChatWithTools(context.Background(), ChatRequest{Messages: []Message{{Role: "user", Content: "hi"}}}, nil); err == nil {
			t.Fatal("expected error for empty base URL")
		}
		if _, err := c.ChatWithTools(context.Background(), ChatRequest{Messages: []Message{{Role: "user", Content: "hi"}}}, func(string) error { return nil }); err == nil {
			t.Fatal("expected error for empty base URL in stream")
		}
	})

	t.Run("non 200 non stream", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, "upstream error")
		}))
		defer srv.Close()
		c := NewOpenAIClient(srv.URL, "sk-test", "gpt-default", 5*time.Second)
		_, err := c.ChatWithTools(context.Background(), ChatRequest{Messages: []Message{{Role: "user", Content: "hi"}}}, nil)
		if err == nil || !strings.Contains(err.Error(), "500") || !strings.Contains(err.Error(), "upstream error") {
			t.Fatalf("err = %v, want status error with snippet", err)
		}
	})

	t.Run("non 200 stream", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, "rate limited")
		}))
		defer srv.Close()
		c := NewOpenAIClient(srv.URL, "sk-test", "gpt-default", 5*time.Second)
		_, err := c.ChatWithTools(context.Background(), ChatRequest{Messages: []Message{{Role: "user", Content: "hi"}}}, func(string) error { return nil })
		if err == nil || !strings.Contains(err.Error(), "429") || !strings.Contains(err.Error(), "rate limited") {
			t.Fatalf("err = %v, want status error with snippet", err)
		}
	})

	t.Run("no choices", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"choices":[]}`)
		}))
		defer srv.Close()
		c := NewOpenAIClient(srv.URL, "sk-test", "gpt-default", 5*time.Second)
		if _, err := c.ChatWithTools(context.Background(), ChatRequest{Messages: []Message{{Role: "user", Content: "hi"}}}, nil); err == nil {
			t.Fatal("expected error when response has no choices")
		}
	})

	t.Run("invalid stream chunk", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {not-json}\n\n")
		}))
		defer srv.Close()
		c := NewOpenAIClient(srv.URL, "sk-test", "gpt-default", 5*time.Second)
		if _, err := c.ChatWithTools(context.Background(), ChatRequest{Messages: []Message{{Role: "user", Content: "hi"}}}, func(string) error { return nil }); err == nil {
			t.Fatal("expected decode stream chunk error")
		}
	})

	t.Run("context canceled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		c := NewOpenAIClient("http://127.0.0.1:1", "sk-test", "gpt-default", 50*time.Millisecond)
		if _, err := c.ChatWithTools(ctx, ChatRequest{Messages: []Message{{Role: "user", Content: "hi"}}}, nil); !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	})
}

func TestOpenAIClientChatWithToolsNonStreamNoToolCalls(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"普通回复"},"finish_reason":"stop"}]}`)
	}))
	defer srv.Close()
	c := NewOpenAIClient(srv.URL, "sk-test", "gpt-default", 5*time.Second)
	turn, err := c.ChatWithTools(context.Background(), ChatRequest{
		Messages: []Message{{Role: "user", Content: "hi"}},
		Tools:    testConsultToolSpecs(),
	}, nil)
	if err != nil {
		t.Fatalf("ChatWithTools error: %v", err)
	}
	if turn.Content != "普通回复" || turn.FinishReason != "stop" || len(turn.ToolCalls) != 0 {
		t.Fatalf("turn mismatch: %+v", turn)
	}
}

func TestOpenAIClientOmitsToolsFieldWhenEmpty(t *testing.T) {
	var gotBodies []map[string]json.RawMessage
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotBodies = append(gotBodies, decodeBody(t, r))
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"ok"}}]}`)
	}))
	defer srv.Close()

	c := NewOpenAIClient(srv.URL, "sk-test", "gpt-default", 5*time.Second)
	req := ChatRequest{Messages: []Message{{Role: "user", Content: "hi"}}}
	if _, err := c.Chat(context.Background(), req); err != nil {
		t.Fatalf("Chat error: %v", err)
	}
	if _, err := c.ChatWithTools(context.Background(), req, nil); err != nil {
		t.Fatalf("ChatWithTools error: %v", err)
	}
	if len(gotBodies) != 2 {
		t.Fatalf("request count = %d, want 2", len(gotBodies))
	}
	for i, body := range gotBodies {
		assertOnlyAllowedKeys(t, body)
		if _, ok := body["tools"]; ok {
			t.Errorf("request[%d] should omit tools when empty: %v", i, body)
		}
	}
}

func TestMessageToolSerialization(t *testing.T) {
	plain, err := json.Marshal(Message{Role: "user", Content: "hi"})
	if err != nil {
		t.Fatalf("marshal plain: %v", err)
	}
	if string(plain) != `{"role":"user","content":"hi"}` {
		t.Errorf("plain message JSON = %s", plain)
	}

	assistant, err := json.Marshal(Message{
		Role:    "assistant",
		Content: "",
		ToolCalls: []ToolCall{{
			ID: "call_1", Name: "tool_0_consult", Arguments: `{"question":"q"}`,
		}},
	})
	if err != nil {
		t.Fatalf("marshal assistant: %v", err)
	}
	var assistantMap map[string]json.RawMessage
	if err := json.Unmarshal(assistant, &assistantMap); err != nil {
		t.Fatalf("unmarshal assistant: %v", err)
	}
	if _, ok := assistantMap["toolCalls"]; !ok {
		t.Errorf("assistant message missing toolCalls: %s", assistant)
	}
	if _, ok := assistantMap["toolCallId"]; ok {
		t.Errorf("assistant message should not have toolCallId: %s", assistant)
	}
	var calls []ToolCall
	if err := json.Unmarshal(assistantMap["toolCalls"], &calls); err != nil {
		t.Fatalf("decode toolCalls: %v", err)
	}
	if len(calls) != 1 || calls[0].ID != "call_1" || calls[0].Name != "tool_0_consult" || calls[0].Arguments != `{"question":"q"}` {
		t.Errorf("toolCalls round-trip mismatch: %+v", calls)
	}

	toolMsg, err := json.Marshal(Message{Role: "tool", Content: "result", ToolCallID: "call_1"})
	if err != nil {
		t.Fatalf("marshal tool: %v", err)
	}
	var toolMap map[string]json.RawMessage
	if err := json.Unmarshal(toolMsg, &toolMap); err != nil {
		t.Fatalf("unmarshal tool: %v", err)
	}
	if string(toolMap["toolCallId"]) != `"call_1"` {
		t.Errorf("tool message toolCallId = %s", toolMap["toolCallId"])
	}
	if _, ok := toolMap["toolCalls"]; ok {
		t.Errorf("tool message should not have toolCalls: %s", toolMsg)
	}

	reqJSON, err := json.Marshal(ChatRequest{Tools: testConsultToolSpecs()})
	if err != nil {
		t.Fatalf("marshal ChatRequest: %v", err)
	}
	if strings.Contains(string(reqJSON), "tool_0_consult") || strings.Contains(string(reqJSON), "Tools") {
		t.Errorf("ChatRequest.Tools should not serialize: %s", reqJSON)
	}
}
