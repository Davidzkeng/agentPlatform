package plugins

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentplatform/internal/tools"
)

func TestHTTPPluginDescriptorAndValidateConfig(t *testing.T) {
	p := NewHTTPPlugin()
	d := p.Descriptor()
	if d.Type != "http" || d.Label != "HTTP 模型服务" || !d.Builtin {
		t.Fatalf("descriptor mismatch: %+v", d)
	}
	if len(d.Capabilities) != 1 || d.Capabilities[0].Name != "consult" {
		t.Fatalf("http capabilities = %+v", d.Capabilities)
	}
	fields := map[string]tools.ConfigField{}
	for _, f := range d.ConfigFields {
		fields[f.Key] = f
	}
	for _, key := range []string{"baseUrl", "model", "apiKeyEnv", "timeoutSeconds", "temperature"} {
		if _, ok := fields[key]; !ok {
			t.Errorf("http configFields missing %q", key)
		}
	}
	if !fields["baseUrl"].Required || !fields["model"].Required {
		t.Errorf("baseUrl/model should be required: %+v", d.ConfigFields)
	}
	if fields["apiKeyEnv"].Default != "LLM_API_KEY" {
		t.Errorf("apiKeyEnv default = %v, want LLM_API_KEY", fields["apiKeyEnv"].Default)
	}
	if len(d.DefaultConfig) == 0 || d.DefaultConfig[0] != '{' {
		t.Errorf("defaultConfig should be JSON object: %s", d.DefaultConfig)
	}

	norm, err := p.ValidateConfig(json.RawMessage(`{"baseUrl":" https://example.com/v1/ ","model":" gpt-4o-mini "}`))
	if err != nil {
		t.Fatalf("ValidateConfig minimal: %v", err)
	}
	var minimal map[string]any
	if err := json.Unmarshal(norm, &minimal); err != nil {
		t.Fatalf("decode normalized http config: %v", err)
	}
	if minimal["baseUrl"] != "https://example.com/v1" || minimal["model"] != "gpt-4o-mini" ||
		minimal["apiKeyEnv"] != "LLM_API_KEY" || minimal["timeoutSeconds"] != float64(120) {
		t.Errorf("normalized minimal config = %s", norm)
	}
	if _, ok := minimal["temperature"]; ok {
		t.Errorf("absent temperature should stay omitted: %s", norm)
	}

	// 显式 temperature=0 应保留。
	zeroTemp, err := p.ValidateConfig(json.RawMessage(`{"baseUrl":"http://127.0.0.1:8080/v1","model":"m","temperature":0,"apiKeyEnv":"MY_KEY","timeoutSeconds":30}`))
	if err != nil {
		t.Fatalf("ValidateConfig zero temperature: %v", err)
	}
	var zeroMap map[string]any
	if err := json.Unmarshal(zeroTemp, &zeroMap); err != nil {
		t.Fatalf("decode zero temp config: %v", err)
	}
	if tempVal, ok := zeroMap["temperature"]; !ok || tempVal != float64(0) {
		t.Errorf("explicit temperature 0 should be preserved: %s", zeroTemp)
	}
	if zeroMap["apiKeyEnv"] != "MY_KEY" || zeroMap["timeoutSeconds"] != float64(30) {
		t.Errorf("normalized zero temp config = %s", zeroTemp)
	}

	invalid := []struct {
		name string
		raw  string
	}{
		{"empty", ``},
		{"missing baseUrl", `{"model":"m"}`},
		{"missing model", `{"baseUrl":"http://127.0.0.1:8080/v1"}`},
		{"ftp scheme", `{"baseUrl":"ftp://example.com/v1","model":"m"}`},
		{"no scheme", `{"baseUrl":"example.com/v1","model":"m"}`},
		{"no host", `{"baseUrl":"http://","model":"m"}`},
		{"unknown field", `{"baseUrl":"http://127.0.0.1:8080/v1","model":"m","extra":1}`},
		{"timeout zero", `{"baseUrl":"http://127.0.0.1:8080/v1","model":"m","timeoutSeconds":0}`},
		{"timeout too large", `{"baseUrl":"http://127.0.0.1:8080/v1","model":"m","timeoutSeconds":601}`},
		{"temperature negative", `{"baseUrl":"http://127.0.0.1:8080/v1","model":"m","temperature":-0.1}`},
		{"temperature too large", `{"baseUrl":"http://127.0.0.1:8080/v1","model":"m","temperature":2.1}`},
		{"null", `null`},
		{"trailing content", `{"baseUrl":"http://127.0.0.1:8080/v1","model":"m"} {}`},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := p.ValidateConfig(json.RawMessage(tc.raw)); err == nil {
				t.Fatalf("ValidateConfig(%s) should fail", tc.raw)
			}
		})
	}

	if _, err := p.Build(tools.AgentSpec{ToolConfig: json.RawMessage(`{"baseUrl":"ftp://x","model":"m"}`)}); err == nil {
		t.Fatal("Build with invalid config should fail")
	}
}

type httpRecordedRequest struct {
	path        string
	auth        string
	contentType string
	body        map[string]json.RawMessage
}

func newHTTPToolServer(t *testing.T, reply string, recorded *[]httpRecordedRequest, status int) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read request body: %v", err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		rec := httpRecordedRequest{
			path:        r.URL.Path,
			auth:        r.Header.Get("Authorization"),
			contentType: r.Header.Get("Content-Type"),
		}
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &rec.body); err != nil {
				t.Errorf("decode request body: %v (%s)", err, string(raw))
			}
		}
		if recorded != nil {
			*recorded = append(*recorded, rec)
		}
		w.Header().Set("Content-Type", "application/json")
		if status != 0 && status != http.StatusOK {
			w.WriteHeader(status)
			_, _ = io.WriteString(w, reply)
			return
		}
		_, _ = io.WriteString(w, reply)
	}))
}

func TestHTTPInvoke(t *testing.T) {
	t.Setenv("TEST_HTTP_KEY", "sk-http-secret")
	var recorded []httpRecordedRequest
	srv := newHTTPToolServer(t, `{"choices":[{"message":{"role":"assistant","content":"  HTTP 模型的建议。  "}}]}`, &recorded, http.StatusOK)
	defer srv.Close()

	p := NewHTTPPlugin()
	rawCfg, err := json.Marshal(map[string]any{
		"baseUrl":        srv.URL + "/v1/",
		"model":          "tool-model",
		"apiKeyEnv":      "TEST_HTTP_KEY",
		"timeoutSeconds": 10,
		"temperature":    0.3,
	})
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	normalized, err := p.ValidateConfig(rawCfg)
	if err != nil {
		t.Fatalf("ValidateConfig: %v", err)
	}
	spec := tools.AgentSpec{
		AgentID:          "agent-http",
		Name:             "HTTP 模型助手",
		Role:             "外部模型工具",
		Responsibilities: "提供模型建议",
		SystemPrompt:     "你是精炼的模型助手。",
		ToolType:         ToolTypeHTTP,
		ToolConfig:       normalized,
		Model:            "agent-model",
		Temperature:      0.9,
	}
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
		Arguments:  json.RawMessage(`{"question":"HTTP 咨询问题？"}`),
		Agent:      spec,
		Context:    testConsultContext(),
	})
	if err != nil {
		t.Fatalf("Invoke: %v", err)
	}
	if res.Text != "HTTP 模型的建议。" {
		t.Fatalf("result text = %q", res.Text)
	}

	if len(recorded) != 1 {
		t.Fatalf("request count = %d, want 1", len(recorded))
	}
	rec := recorded[0]
	if rec.path != "/v1/chat/completions" {
		t.Errorf("path = %q, want /v1/chat/completions", rec.path)
	}
	if rec.auth != "Bearer sk-http-secret" {
		t.Errorf("Authorization = %q", rec.auth)
	}
	if !strings.HasPrefix(rec.contentType, "application/json") {
		t.Errorf("Content-Type = %q", rec.contentType)
	}
	for key := range rec.body {
		switch key {
		case "model", "messages", "temperature", "max_tokens", "stream":
		default:
			t.Errorf("unexpected request body field %q", key)
		}
	}
	var model string
	if err := json.Unmarshal(rec.body["model"], &model); err != nil || model != "tool-model" {
		t.Errorf("model = %q (err=%v), want tool-model", model, err)
	}
	var temperature float64
	if err := json.Unmarshal(rec.body["temperature"], &temperature); err != nil || temperature != 0.3 {
		t.Errorf("temperature = %v (err=%v), want 0.3 (config overrides Agent)", temperature, err)
	}
	var messages []struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}
	if err := json.Unmarshal(rec.body["messages"], &messages); err != nil {
		t.Fatalf("decode messages: %v", err)
	}
	if len(messages) != 2 || messages[0].Role != "system" || messages[1].Role != "user" {
		t.Fatalf("messages = %+v", messages)
	}
	for _, want := range []string{"HTTP 模型助手", "外部模型工具", "提供模型建议", "你是精炼的模型助手。"} {
		if !strings.Contains(messages[0].Content, want) {
			t.Errorf("system message should contain %q: %s", want, messages[0].Content)
		}
	}
	for _, want := range []string{"HTTP 咨询问题？", "Q1 版本上线计划", "给出反例与缓释建议"} {
		if !strings.Contains(messages[1].Content, want) {
			t.Errorf("user message should contain %q: %s", want, messages[1].Content)
		}
	}
}

func TestHTTPInvokeTemperatureFallsBackToSpec(t *testing.T) {
	t.Setenv("TEST_HTTP_FALLBACK_KEY", "sk-fallback")
	var recorded []httpRecordedRequest
	srv := newHTTPToolServer(t, `{"choices":[{"message":{"content":"ok"}}]}`, &recorded, http.StatusOK)
	defer srv.Close()

	p := NewHTTPPlugin()
	cfg := json.RawMessage(`{"baseUrl":"` + srv.URL + `/v1","model":"m","apiKeyEnv":"TEST_HTTP_FALLBACK_KEY"}`)
	normalized, err := p.ValidateConfig(cfg)
	if err != nil {
		t.Fatalf("ValidateConfig: %v", err)
	}
	tool, err := p.Build(tools.AgentSpec{ToolType: ToolTypeHTTP, ToolConfig: normalized, Name: "A", Temperature: 0.65})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if _, err := tool.Invoke(context.Background(), tools.Invocation{
		Capability: "consult",
		Arguments:  json.RawMessage(`{"question":"q"}`),
	}); err != nil {
		t.Fatalf("Invoke: %v", err)
	}
	var temperature float64
	if err := json.Unmarshal(recorded[0].body["temperature"], &temperature); err != nil {
		t.Fatalf("decode temperature: %v", err)
	}
	if temperature != 0.65 {
		t.Errorf("temperature = %v, want spec temperature 0.65", temperature)
	}
}

func TestHTTPInvokeMissingAPIKey(t *testing.T) {
	t.Setenv("MISSING_HTTP_KEY_FOR_TEST", "")
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"ok"}}]}`)
	}))
	defer srv.Close()

	p := NewHTTPPlugin()
	normalized, err := p.ValidateConfig(json.RawMessage(`{"baseUrl":"` + srv.URL + `/v1","model":"m","apiKeyEnv":"MISSING_HTTP_KEY_FOR_TEST"}`))
	if err != nil {
		t.Fatalf("ValidateConfig: %v", err)
	}
	tool, err := p.Build(tools.AgentSpec{ToolType: ToolTypeHTTP, ToolConfig: normalized})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	_, err = tool.Invoke(context.Background(), tools.Invocation{
		Capability: "consult",
		Arguments:  json.RawMessage(`{"question":"q"}`),
	})
	if err == nil || !strings.Contains(err.Error(), "MISSING_HTTP_KEY_FOR_TEST") {
		t.Fatalf("missing key err = %v, want env var name", err)
	}
	if atomic.LoadInt32(&hits) != 0 {
		t.Errorf("server should not be called when api key is missing, hits = %d", hits)
	}
}

func TestHTTPInvokeServerErrorAndEmptyReply(t *testing.T) {
	t.Setenv("TEST_HTTP_ERR_KEY", "sk-err")
	p := NewHTTPPlugin()

	t.Run("non-200", func(t *testing.T) {
		var recorded []httpRecordedRequest
		srv := newHTTPToolServer(t, "upstream down", &recorded, http.StatusBadGateway)
		defer srv.Close()
		normalized, err := p.ValidateConfig(json.RawMessage(`{"baseUrl":"` + srv.URL + `/v1","model":"m","apiKeyEnv":"TEST_HTTP_ERR_KEY"}`))
		if err != nil {
			t.Fatalf("ValidateConfig: %v", err)
		}
		tool, err := p.Build(tools.AgentSpec{ToolType: ToolTypeHTTP, ToolConfig: normalized})
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		_, err = tool.Invoke(context.Background(), tools.Invocation{
			Capability: "consult",
			Arguments:  json.RawMessage(`{"question":"q"}`),
		})
		if err == nil || !strings.Contains(err.Error(), "502") || !strings.Contains(err.Error(), "upstream down") {
			t.Fatalf("non-200 err = %v, want status and snippet", err)
		}
	})

	t.Run("empty content", func(t *testing.T) {
		var recorded []httpRecordedRequest
		srv := newHTTPToolServer(t, `{"choices":[{"message":{"content":"   "}}]}`, &recorded, http.StatusOK)
		defer srv.Close()
		normalized, err := p.ValidateConfig(json.RawMessage(`{"baseUrl":"` + srv.URL + `/v1","model":"m","apiKeyEnv":"TEST_HTTP_ERR_KEY"}`))
		if err != nil {
			t.Fatalf("ValidateConfig: %v", err)
		}
		tool, err := p.Build(tools.AgentSpec{ToolType: ToolTypeHTTP, ToolConfig: normalized})
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		_, err = tool.Invoke(context.Background(), tools.Invocation{
			Capability: "consult",
			Arguments:  json.RawMessage(`{"question":"q"}`),
		})
		if err == nil || !strings.Contains(err.Error(), "为空") {
			t.Fatalf("empty content err = %v", err)
		}
	})

	t.Run("unsupported capability", func(t *testing.T) {
		var recorded []httpRecordedRequest
		srv := newHTTPToolServer(t, `{"choices":[{"message":{"content":"ok"}}]}`, &recorded, http.StatusOK)
		defer srv.Close()
		normalized, err := p.ValidateConfig(json.RawMessage(`{"baseUrl":"` + srv.URL + `/v1","model":"m","apiKeyEnv":"TEST_HTTP_ERR_KEY"}`))
		if err != nil {
			t.Fatalf("ValidateConfig: %v", err)
		}
		tool, err := p.Build(tools.AgentSpec{ToolType: ToolTypeHTTP, ToolConfig: normalized})
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		if _, err := tool.Invoke(context.Background(), tools.Invocation{
			Capability: "other",
			Arguments:  json.RawMessage(`{"question":"q"}`),
		}); err == nil {
			t.Fatal("unsupported capability should fail")
		}
	})
}

func TestHTTPInvokeTimeout(t *testing.T) {
	t.Setenv("TEST_HTTP_TIMEOUT_KEY", "sk-timeout")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(3 * time.Second):
		}
	}))
	defer srv.Close()

	p := NewHTTPPlugin()
	normalized, err := p.ValidateConfig(json.RawMessage(`{"baseUrl":"` + srv.URL + `/v1","model":"m","apiKeyEnv":"TEST_HTTP_TIMEOUT_KEY","timeoutSeconds":1}`))
	if err != nil {
		t.Fatalf("ValidateConfig: %v", err)
	}
	tool, err := p.Build(tools.AgentSpec{ToolType: ToolTypeHTTP, ToolConfig: normalized})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	start := time.Now()
	_, err = tool.Invoke(context.Background(), tools.Invocation{
		Capability: "consult",
		Arguments:  json.RawMessage(`{"question":"q"}`),
	})
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("Invoke should fail on timeout")
	}
	if elapsed > 2500*time.Millisecond {
		t.Fatalf("timeout took %v, want < 2.5s", elapsed)
	}
	lower := strings.ToLower(err.Error())
	if !strings.Contains(lower, "timeout") && !strings.Contains(lower, "deadline") {
		t.Errorf("timeout error should mention timeout/deadline: %v", err)
	}
}
