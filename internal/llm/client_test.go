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

func decodeBody(t *testing.T, r *http.Request) map[string]json.RawMessage {
	t.Helper()
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatalf("read request body: %v", err)
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("decode request body: %v (raw=%s)", err, string(raw))
	}
	return body
}

func assertOnlyAllowedKeys(t *testing.T, body map[string]json.RawMessage) {
	t.Helper()
	allowed := map[string]bool{
		"model":       true,
		"messages":    true,
		"temperature": true,
		"max_tokens":  true,
		"stream":      true,
		"tools":       true,
	}
	for key := range body {
		if !allowed[key] {
			t.Errorf("unexpected field %q in request body", key)
		}
	}
	if _, ok := body["kind"]; ok {
		t.Errorf("request body must not contain kind")
	}
	if _, ok := body["hints"]; ok {
		t.Errorf("request body must not contain hints")
	}
}

func TestOpenAIClientChat(t *testing.T) {
	var gotPath, gotMethod, gotAuth, gotContentType string
	var gotBody map[string]json.RawMessage

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotMethod = r.Method
		gotAuth = r.Header.Get("Authorization")
		gotContentType = r.Header.Get("Content-Type")
		gotBody = decodeBody(t, r)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"你好，世界"}}]}`)
	}))
	defer srv.Close()

	c := NewOpenAIClient(srv.URL+"/v1/", "sk-test", "gpt-default", 5*time.Second)
	resp, err := c.Chat(context.Background(), ChatRequest{
		Messages:    []Message{{Role: "system", Content: "sys"}, {Role: "user", Content: "hi"}},
		Temperature: 0.7,
		MaxTokens:   128,
		Kind:        KindSpeech,
		Hints:       RequestHints{Topic: "不应发送", AgentName: "不应发送"},
	})
	if err != nil {
		t.Fatalf("Chat returned error: %v", err)
	}
	if resp != "你好，世界" {
		t.Fatalf("unexpected content: %q", resp)
	}

	if gotPath != "/v1/chat/completions" {
		t.Errorf("path = %q, want /v1/chat/completions", gotPath)
	}
	if gotMethod != http.MethodPost {
		t.Errorf("method = %q, want POST", gotMethod)
	}
	if gotAuth != "Bearer sk-test" {
		t.Errorf("Authorization = %q, want Bearer sk-test", gotAuth)
	}
	if !strings.HasPrefix(gotContentType, "application/json") {
		t.Errorf("Content-Type = %q, want application/json", gotContentType)
	}

	assertOnlyAllowedKeys(t, gotBody)

	var model string
	if err := json.Unmarshal(gotBody["model"], &model); err != nil {
		t.Fatalf("decode model: %v", err)
	}
	if model != "gpt-default" {
		t.Errorf("model = %q, want gpt-default", model)
	}

	var stream bool
	if err := json.Unmarshal(gotBody["stream"], &stream); err != nil {
		t.Fatalf("decode stream: %v", err)
	}
	if stream {
		t.Errorf("stream = true, want false for Chat")
	}

	var temperature float64
	if err := json.Unmarshal(gotBody["temperature"], &temperature); err != nil {
		t.Fatalf("decode temperature: %v", err)
	}
	if temperature != 0.7 {
		t.Errorf("temperature = %v, want 0.7", temperature)
	}

	var maxTokens int
	if err := json.Unmarshal(gotBody["max_tokens"], &maxTokens); err != nil {
		t.Fatalf("decode max_tokens: %v", err)
	}
	if maxTokens != 128 {
		t.Errorf("max_tokens = %d, want 128", maxTokens)
	}

	var messages []Message
	if err := json.Unmarshal(gotBody["messages"], &messages); err != nil {
		t.Fatalf("decode messages: %v", err)
	}
	if len(messages) != 2 || messages[0].Role != "system" || messages[1].Content != "hi" {
		t.Errorf("unexpected messages: %+v", messages)
	}
}

func TestOpenAIClientChatModelOverride(t *testing.T) {
	var model string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := decodeBody(t, r)
		_ = json.Unmarshal(body["model"], &model)
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"ok"}}]}`)
	}))
	defer srv.Close()

	c := NewOpenAIClient(srv.URL, "sk-test", "gpt-default", 5*time.Second)
	if _, err := c.Chat(context.Background(), ChatRequest{Model: "gpt-custom", Messages: []Message{{Role: "user", Content: "hi"}}}); err != nil {
		t.Fatalf("Chat returned error: %v", err)
	}
	if model != "gpt-custom" {
		t.Errorf("model = %q, want gpt-custom", model)
	}
}

func TestOpenAIClientChatNoAPIKey(t *testing.T) {
	var hasAuth bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, hasAuth = r.Header["Authorization"]
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"ok"}}]}`)
	}))
	defer srv.Close()

	c := NewOpenAIClient(srv.URL, "", "gpt-default", 5*time.Second)
	if _, err := c.Chat(context.Background(), ChatRequest{Messages: []Message{{Role: "user", Content: "hi"}}}); err != nil {
		t.Fatalf("Chat returned error: %v", err)
	}
	if hasAuth {
		t.Errorf("Authorization header should be absent when apiKey is empty")
	}
}

func TestOpenAIClientEmptyBaseURL(t *testing.T) {
	c := NewOpenAIClient("", "sk-test", "gpt-default", 5*time.Second)
	if _, err := c.Chat(context.Background(), ChatRequest{}); err == nil {
		t.Fatal("expected error for empty base URL, got nil")
	}
	if _, err := c.ChatStream(context.Background(), ChatRequest{}, nil); err == nil {
		t.Fatal("expected error for empty base URL in ChatStream, got nil")
	}
}

func TestOpenAIClientChatNon200(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, "upstream exploded")
	}))
	defer srv.Close()

	c := NewOpenAIClient(srv.URL, "sk-test", "gpt-default", 5*time.Second)
	_, err := c.Chat(context.Background(), ChatRequest{Messages: []Message{{Role: "user", Content: "hi"}}})
	if err == nil {
		t.Fatal("expected error for non-200 response, got nil")
	}
	if !strings.Contains(err.Error(), "500") {
		t.Errorf("error should contain status code 500: %v", err)
	}
	if !strings.Contains(err.Error(), "upstream exploded") {
		t.Errorf("error should contain response snippet: %v", err)
	}
}

func TestOpenAIClientChatNoChoices(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"choices":[]}`)
	}))
	defer srv.Close()

	c := NewOpenAIClient(srv.URL, "sk-test", "gpt-default", 5*time.Second)
	if _, err := c.Chat(context.Background(), ChatRequest{Messages: []Message{{Role: "user", Content: "hi"}}}); err == nil {
		t.Fatal("expected error when response has no choices")
	}
}

func TestOpenAIClientChatStream(t *testing.T) {
	var gotPath, gotAuth string
	var gotBody map[string]json.RawMessage

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		gotBody = decodeBody(t, r)
		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)

		lines := []string{
			": keep-alive comment",
			"",
			`data: {"choices":[{"delta":{"role":"assistant"}}]}`,
			"",
			`data: {"choices":[{"delta":{"content":"你好"}}]}`,
			"",
			": another comment",
			`data: {"choices":[{"delta":{"content":"，"}}]}`,
			`data: {"choices":[{"delta":{"content":"世界"}}]}`,
			"",
			"data: [DONE]",
			"",
		}
		for _, line := range lines {
			_, _ = io.WriteString(w, line+"\n")
			flusher.Flush()
		}
	}))
	defer srv.Close()

	c := NewOpenAIClient(srv.URL+"/v1", "sk-stream", "gpt-default", 5*time.Second)
	var deltas []string
	full, err := c.ChatStream(context.Background(), ChatRequest{
		Messages:    []Message{{Role: "user", Content: "hi"}},
		Temperature: 0.3,
		MaxTokens:   64,
		Kind:        KindSummary,
		Hints:       RequestHints{Topic: "不应发送"},
	}, func(delta string) error {
		deltas = append(deltas, delta)
		return nil
	})
	if err != nil {
		t.Fatalf("ChatStream returned error: %v", err)
	}
	if full != "你好，世界" {
		t.Errorf("full = %q, want 你好，世界", full)
	}
	if strings.Join(deltas, "") != "你好，世界" {
		t.Errorf("deltas joined = %q, want 你好，世界", strings.Join(deltas, ""))
	}
	if len(deltas) != 3 {
		t.Errorf("deltas count = %d, want 3 (%v)", len(deltas), deltas)
	}

	if gotPath != "/v1/chat/completions" {
		t.Errorf("path = %q, want /v1/chat/completions", gotPath)
	}
	if gotAuth != "Bearer sk-stream" {
		t.Errorf("Authorization = %q, want Bearer sk-stream", gotAuth)
	}
	assertOnlyAllowedKeys(t, gotBody)

	var stream bool
	if err := json.Unmarshal(gotBody["stream"], &stream); err != nil {
		t.Fatalf("decode stream: %v", err)
	}
	if !stream {
		t.Errorf("stream = false, want true for ChatStream")
	}
}

func TestOpenAIClientChatStreamOnDeltaError(t *testing.T) {
	serverDone := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(serverDone)
		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		for i := 0; i < 20; i++ {
			_, _ = fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":\"c%d\"}}]}\n\n", i)
			flusher.Flush()
		}
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	sentinel := errors.New("stop now")
	c := NewOpenAIClient(srv.URL, "sk-test", "gpt-default", 5*time.Second)
	calls := 0
	full, err := c.ChatStream(context.Background(), ChatRequest{
		Messages: []Message{{Role: "user", Content: "hi"}},
	}, func(delta string) error {
		calls++
		if calls == 2 {
			return sentinel
		}
		return nil
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("err = %v, want sentinel error", err)
	}
	if full != "" {
		t.Errorf("full = %q, want empty on onDelta error", full)
	}
	if calls != 2 {
		t.Errorf("calls = %d, want 2", calls)
	}
}

func TestOpenAIClientChatStreamNon200(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, "rate limited")
	}))
	defer srv.Close()

	c := NewOpenAIClient(srv.URL, "sk-test", "gpt-default", 5*time.Second)
	_, err := c.ChatStream(context.Background(), ChatRequest{
		Messages: []Message{{Role: "user", Content: "hi"}},
	}, func(delta string) error { return nil })
	if err == nil {
		t.Fatal("expected error for non-200 stream response, got nil")
	}
	if !strings.Contains(err.Error(), "429") {
		t.Errorf("error should contain status code 429: %v", err)
	}
	if !strings.Contains(err.Error(), "rate limited") {
		t.Errorf("error should contain response snippet: %v", err)
	}
}

func TestOpenAIClientChatStreamContextCancel(t *testing.T) {
	streamStarted := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}]}\n\n")
		flusher.Flush()
		select {
		case <-streamStarted:
		default:
			close(streamStarted)
		}
		<-r.Context().Done()
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	c := NewOpenAIClient(srv.URL, "sk-test", "gpt-default", 10*time.Second)
	_, err := c.ChatStream(ctx, ChatRequest{
		Messages: []Message{{Role: "user", Content: "hi"}},
	}, func(delta string) error {
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func TestOpenAIClientTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(300 * time.Millisecond):
		}
	}))
	defer srv.Close()

	c := NewOpenAIClient(srv.URL, "sk-test", "gpt-default", 50*time.Millisecond)
	_, err := c.Chat(context.Background(), ChatRequest{Messages: []Message{{Role: "user", Content: "hi"}}})
	if err == nil {
		t.Fatal("expected timeout error, got nil")
	}
}
