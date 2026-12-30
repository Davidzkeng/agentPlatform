package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentplatform/internal/tools"
)

type remoteRecordedRequest struct {
	method      string
	path        string
	auth        string
	contentType string
	body        map[string]any
}

func newRemoteToolServer(t *testing.T, status int, reply string, recorded *[]remoteRecordedRequest) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read request body: %v", err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		rec := remoteRecordedRequest{
			method:      r.Method,
			path:        r.URL.Path,
			auth:        r.Header.Get("Authorization"),
			contentType: r.Header.Get("Content-Type"),
		}
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &rec.body); err != nil {
				t.Errorf("decode remote request body: %v (%s)", err, string(raw))
			}
		}
		if recorded != nil {
			*recorded = append(*recorded, rec)
		}
		w.Header().Set("Content-Type", "application/json")
		if status != 0 && status != http.StatusOK {
			w.WriteHeader(status)
		}
		_, _ = io.WriteString(w, reply)
	}))
}

func remoteTestCapabilities() []map[string]any {
	return []map[string]any{
		{
			"name":        "get_status",
			"description": "获取机器人当前状态",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			"name":        "perform_skill",
			"description": "让机器人执行指定技能",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"skill":  map[string]any{"type": "string"},
					"params": map[string]any{"type": "object"},
				},
				"required": []string{"skill"},
			},
		},
	}
}

func TestRemotePluginDescriptorAndValidateConfig(t *testing.T) {
	p := NewRemotePlugin()
	d := p.Descriptor()
	if d.Type != "remote" || d.Label != "外部工具服务" || !d.Builtin {
		t.Fatalf("descriptor mismatch: %+v", d)
	}
	if len(d.Capabilities) != 0 {
		t.Errorf("remote descriptor capabilities should be empty (config driven): %+v", d.Capabilities)
	}
	fields := map[string]tools.ConfigField{}
	for _, f := range d.ConfigFields {
		fields[f.Key] = f
	}
	for _, key := range []string{"baseUrl", "invokePath", "apiKeyEnv", "timeoutSeconds", "capabilities"} {
		if _, ok := fields[key]; !ok {
			t.Errorf("remote configFields missing %q", key)
		}
	}
	if !fields["baseUrl"].Required || !fields["capabilities"].Required {
		t.Errorf("baseUrl/capabilities should be required: %+v", d.ConfigFields)
	}
	if fields["capabilities"].Kind != tools.ConfigFieldKindJSON {
		t.Errorf("capabilities kind = %q, want json", fields["capabilities"].Kind)
	}
	if len(d.DefaultConfig) == 0 || d.DefaultConfig[0] != '{' {
		t.Errorf("defaultConfig should be JSON object: %s", d.DefaultConfig)
	}
	if len(d.Presets) != 0 {
		t.Errorf("remote presets should be empty: %+v", d.Presets)
	}

	// 最小合法配置规范化默认值。
	raw := `{"baseUrl":" http://127.0.0.1:9000/ ","capabilities":[{"name":"get_status","description":" 状态 ","inputSchema":{"type":"object"}}]}`
	norm, err := p.ValidateConfig(json.RawMessage(raw))
	if err != nil {
		t.Fatalf("ValidateConfig minimal: %v", err)
	}
	var minimal map[string]any
	if err := json.Unmarshal(norm, &minimal); err != nil {
		t.Fatalf("decode normalized remote config: %v", err)
	}
	if minimal["baseUrl"] != "http://127.0.0.1:9000" || minimal["invokePath"] != "/invoke" || minimal["timeoutSeconds"] != float64(120) {
		t.Errorf("normalized minimal config = %s", norm)
	}
	if _, ok := minimal["apiKeyEnv"]; ok {
		t.Errorf("empty apiKeyEnv should be omitted: %s", norm)
	}
	caps, ok := minimal["capabilities"].([]any)
	if !ok || len(caps) != 1 {
		t.Fatalf("normalized capabilities = %+v", minimal["capabilities"])
	}
	cap0, ok := caps[0].(map[string]any)
	if !ok || cap0["name"] != "get_status" || cap0["description"] != "状态" {
		t.Errorf("normalized capability[0] = %+v", caps[0])
	}
	if schema, ok := cap0["inputSchema"].(map[string]any); !ok || schema["type"] != "object" {
		t.Errorf("normalized capability inputSchema = %+v", cap0["inputSchema"])
	}

	// invokePath 自动补前导斜杠，空 description 保留为空字符串。
	norm2, err := p.ValidateConfig(json.RawMessage(`{"baseUrl":"https://example.com","invokePath":"api/invoke","capabilities":[{"name":"perform-skill","inputSchema":{}}]}`))
	if err != nil {
		t.Fatalf("ValidateConfig invokePath: %v", err)
	}
	var minimal2 map[string]any
	if err := json.Unmarshal(norm2, &minimal2); err != nil {
		t.Fatalf("decode normalized config 2: %v", err)
	}
	if minimal2["invokePath"] != "/api/invoke" {
		t.Errorf("invokePath = %v, want /api/invoke", minimal2["invokePath"])
	}

	longName := strings.Repeat("a", 65)
	invalid := []struct {
		name string
		raw  string
	}{
		{"empty", ``},
		{"empty object", `{}`},
		{"missing baseUrl", `{"capabilities":[{"name":"get_status","inputSchema":{}}]}`},
		{"bad scheme", `{"baseUrl":"ftp://127.0.0.1:9000","capabilities":[{"name":"get_status","inputSchema":{}}]}`},
		{"missing capabilities", `{"baseUrl":"http://127.0.0.1:9000"}`},
		{"empty capabilities", `{"baseUrl":"http://127.0.0.1:9000","capabilities":[]}`},
		{"null capabilities", `{"baseUrl":"http://127.0.0.1:9000","capabilities":null}`},
		{"unknown field", `{"baseUrl":"http://127.0.0.1:9000","capabilities":[{"name":"get_status","inputSchema":{}}],"extra":1}`},
		{"unknown capability field", `{"baseUrl":"http://127.0.0.1:9000","capabilities":[{"name":"get_status","inputSchema":{},"extra":1}]}`},
		{"blank capability name", `{"baseUrl":"http://127.0.0.1:9000","capabilities":[{"name":"","inputSchema":{}}]}`},
		{"invalid capability name", `{"baseUrl":"http://127.0.0.1:9000","capabilities":[{"name":"bad name","inputSchema":{}}]}`},
		{"invalid capability name chars", `{"baseUrl":"http://127.0.0.1:9000","capabilities":[{"name":"get.status","inputSchema":{}}]}`},
		{"capability name too long", fmt.Sprintf(`{"baseUrl":"http://127.0.0.1:9000","capabilities":[{"name":%q,"inputSchema":{}}]}`, longName)},
		{"duplicate capability", `{"baseUrl":"http://127.0.0.1:9000","capabilities":[{"name":"get_status","inputSchema":{}},{"name":"get_status","inputSchema":{}}]}`},
		{"missing inputSchema", `{"baseUrl":"http://127.0.0.1:9000","capabilities":[{"name":"get_status"}]}`},
		{"null inputSchema", `{"baseUrl":"http://127.0.0.1:9000","capabilities":[{"name":"get_status","inputSchema":null}]}`},
		{"array inputSchema", `{"baseUrl":"http://127.0.0.1:9000","capabilities":[{"name":"get_status","inputSchema":[]}]}`},
		{"string inputSchema", `{"baseUrl":"http://127.0.0.1:9000","capabilities":[{"name":"get_status","inputSchema":"object"}]}`},
		{"timeout zero", `{"baseUrl":"http://127.0.0.1:9000","timeoutSeconds":0,"capabilities":[{"name":"get_status","inputSchema":{}}]}`},
		{"timeout too large", `{"baseUrl":"http://127.0.0.1:9000","timeoutSeconds":601,"capabilities":[{"name":"get_status","inputSchema":{}}]}`},
		{"null", `null`},
		{"trailing content", `{"baseUrl":"http://127.0.0.1:9000","capabilities":[{"name":"get_status","inputSchema":{}}]} {}`},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := p.ValidateConfig(json.RawMessage(tc.raw)); err == nil {
				t.Fatalf("ValidateConfig(%s) should fail", tc.raw)
			}
		})
	}

	if _, err := p.Build(tools.AgentSpec{ToolConfig: json.RawMessage(`{"baseUrl":"http://127.0.0.1:9000"}`)}); err == nil {
		t.Fatal("Build with invalid config should fail")
	}
}

func TestRemoteBuildCapabilities(t *testing.T) {
	p := NewRemotePlugin()
	rawCfg, err := json.Marshal(map[string]any{
		"baseUrl":      "http://127.0.0.1:9000",
		"capabilities": remoteTestCapabilities(),
	})
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	normalized, err := p.ValidateConfig(rawCfg)
	if err != nil {
		t.Fatalf("ValidateConfig: %v", err)
	}
	tool, err := p.Build(tools.AgentSpec{ToolType: ToolTypeRemote, ToolConfig: normalized})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	caps := tool.Capabilities()
	if len(caps) != 2 {
		t.Fatalf("capabilities len = %d, want 2: %+v", len(caps), caps)
	}
	if caps[0].Name != "get_status" || caps[0].Description != "获取机器人当前状态" {
		t.Errorf("capability[0] = %+v", caps[0])
	}
	if caps[1].Name != "perform_skill" || caps[1].InputSchema["type"] != "object" {
		t.Errorf("capability[1] = %+v", caps[1])
	}
	required, ok := caps[1].InputSchema["required"].([]any)
	if !ok || len(required) != 1 || required[0] != "skill" {
		t.Errorf("capability[1] schema required = %+v", caps[1].InputSchema["required"])
	}
}

func TestRemoteInvokePayloadAuthAndResponse(t *testing.T) {
	t.Setenv("TEST_REMOTE_KEY", "sk-remote-secret")
	var recorded []remoteRecordedRequest
	srv := newRemoteToolServer(t, http.StatusOK, `{"text":"  已执行技能 wave  ","data":{"ok":true,"echo":"wave"}}`, &recorded)
	defer srv.Close()

	p := NewRemotePlugin()
	rawCfg, err := json.Marshal(map[string]any{
		"baseUrl":        srv.URL + "/",
		"invokePath":     "/api/tools",
		"apiKeyEnv":      "TEST_REMOTE_KEY",
		"timeoutSeconds": 10,
		"capabilities":   remoteTestCapabilities(),
	})
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	normalized, err := p.ValidateConfig(rawCfg)
	if err != nil {
		t.Fatalf("ValidateConfig: %v", err)
	}
	spec := tools.AgentSpec{
		AgentID:          "agent-robot",
		Name:             "机器人助手",
		Role:             "机器人工具",
		Responsibilities: "执行机器人动作",
		SystemPrompt:     "你是机器人工具。",
		ToolType:         ToolTypeRemote,
		ToolConfig:       normalized,
		Model:            "gpt-robot",
	}
	tool, err := p.Build(spec)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	args := json.RawMessage(`{"skill":"wave","params":{"count":2}}`)
	res, err := tool.Invoke(context.Background(), tools.Invocation{
		Capability: "perform_skill",
		Arguments:  args,
		Agent:      spec,
		Context:    testConsultContext(),
	})
	if err != nil {
		t.Fatalf("Invoke: %v", err)
	}
	if res.Text != "已执行技能 wave" {
		t.Fatalf("result text = %q", res.Text)
	}
	if !json.Valid(res.Data) {
		t.Fatalf("result data is not valid JSON: %s", res.Data)
	}
	var data map[string]any
	if err := json.Unmarshal(res.Data, &data); err != nil {
		t.Fatalf("decode result data: %v", err)
	}
	if data["ok"] != true || data["echo"] != "wave" {
		t.Errorf("result data = %+v", data)
	}

	if len(recorded) != 1 {
		t.Fatalf("request count = %d, want 1", len(recorded))
	}
	rec := recorded[0]
	if rec.method != http.MethodPost {
		t.Errorf("method = %q, want POST", rec.method)
	}
	if rec.path != "/api/tools" {
		t.Errorf("path = %q, want /api/tools", rec.path)
	}
	if rec.auth != "Bearer sk-remote-secret" {
		t.Errorf("Authorization = %q", rec.auth)
	}
	if !strings.HasPrefix(rec.contentType, "application/json") {
		t.Errorf("Content-Type = %q", rec.contentType)
	}

	if rec.body["capability"] != "perform_skill" {
		t.Errorf("capability = %v", rec.body["capability"])
	}
	gotArgs, ok := rec.body["arguments"].(map[string]any)
	if !ok {
		t.Fatalf("arguments = %+v", rec.body["arguments"])
	}
	if gotArgs["skill"] != "wave" {
		t.Errorf("arguments.skill = %v", gotArgs["skill"])
	}
	params, ok := gotArgs["params"].(map[string]any)
	if !ok || params["count"] != float64(2) {
		t.Errorf("arguments.params = %+v", gotArgs["params"])
	}

	agent, ok := rec.body["agent"].(map[string]any)
	if !ok {
		t.Fatalf("agent = %+v", rec.body["agent"])
	}
	wantAgent := map[string]any{
		"agentId":          "agent-robot",
		"name":             "机器人助手",
		"role":             "机器人工具",
		"responsibilities": "执行机器人动作",
		"systemPrompt":     "你是机器人工具。",
		"toolType":         "remote",
		"model":            "gpt-robot",
	}
	if !reflect.DeepEqual(agent, wantAgent) {
		t.Errorf("agent payload = %#v, want %#v", agent, wantAgent)
	}

	callCtx, ok := rec.body["context"].(map[string]any)
	if !ok {
		t.Fatalf("context = %+v", rec.body["context"])
	}
	for key, want := range map[string]any{
		"meetingId":    "meeting-1",
		"topic":        "Q1 版本上线计划",
		"agenda":       "确定范围、排期与风险",
		"protocol":     "planning",
		"phaseKey":     "challenge",
		"phaseName":    "风险与依赖",
		"goal":         "识别上线风险与依赖",
		"instructions": "给出反例与缓释建议",
	} {
		if callCtx[key] != want {
			t.Errorf("context.%s = %v, want %v", key, callCtx[key], want)
		}
	}
	transcript, ok := callCtx["transcript"].([]any)
	if !ok || len(transcript) != 1 {
		t.Fatalf("context.transcript = %+v", callCtx["transcript"])
	}
	entry, ok := transcript[0].(map[string]any)
	if !ok || entry["senderName"] != "产品经理" || entry["content"] != "建议先上线核心功能" {
		t.Errorf("context.transcript[0] = %+v", transcript[0])
	}
	artifacts, ok := callCtx["priorArtifacts"].([]any)
	if !ok || len(artifacts) != 1 {
		t.Fatalf("context.priorArtifacts = %+v", callCtx["priorArtifacts"])
	}
	artifact, ok := artifacts[0].(map[string]any)
	if !ok || artifact["phaseKey"] != "frame" || artifact["summary"] != "确定 Q1 上线目标" {
		t.Errorf("context.priorArtifacts[0] = %+v", artifacts[0])
	}
	issues, ok := callCtx["unresolvedIssues"].([]any)
	if !ok || len(issues) != 1 || issues[0] != "排期依赖第三方团队" {
		t.Errorf("context.unresolvedIssues = %+v", callCtx["unresolvedIssues"])
	}
}

func TestRemoteInvokeDefaultPathNoAuthAndEmptyContextArrays(t *testing.T) {
	var recorded []remoteRecordedRequest
	srv := newRemoteToolServer(t, http.StatusOK, `{"text":"ok"}`, &recorded)
	defer srv.Close()

	p := NewRemotePlugin()
	rawCfg, err := json.Marshal(map[string]any{
		"baseUrl":      srv.URL,
		"capabilities": remoteTestCapabilities(),
	})
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	normalized, err := p.ValidateConfig(rawCfg)
	if err != nil {
		t.Fatalf("ValidateConfig: %v", err)
	}
	tool, err := p.Build(tools.AgentSpec{AgentID: "agent-2", Name: "机器人", ToolType: ToolTypeRemote, ToolConfig: normalized})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	res, err := tool.Invoke(context.Background(), tools.Invocation{
		Capability: "get_status",
		Arguments:  nil,
	})
	if err != nil {
		t.Fatalf("Invoke: %v", err)
	}
	if res.Text != "ok" || len(res.Data) != 0 {
		t.Fatalf("result = %+v", res)
	}
	rec := recorded[0]
	if rec.path != "/invoke" {
		t.Errorf("path = %q, want /invoke", rec.path)
	}
	if rec.auth != "" {
		t.Errorf("Authorization should be empty without apiKeyEnv, got %q", rec.auth)
	}
	if gotArgs, ok := rec.body["arguments"].(map[string]any); !ok || len(gotArgs) != 0 {
		t.Errorf("nil arguments should be sent as {}: %+v", rec.body["arguments"])
	}
	callCtx, ok := rec.body["context"].(map[string]any)
	if !ok {
		t.Fatalf("context = %+v", rec.body["context"])
	}
	for _, key := range []string{"transcript", "priorArtifacts", "unresolvedIssues"} {
		arr, ok := callCtx[key].([]any)
		if !ok || len(arr) != 0 {
			t.Errorf("context.%s should be empty array, got %#v", key, callCtx[key])
		}
	}
}

func TestRemoteInvokeErrors(t *testing.T) {
	p := NewRemotePlugin()
	makeTool := func(t *testing.T, baseURL string, extra map[string]any) tools.Tool {
		t.Helper()
		cfg := map[string]any{
			"baseUrl":      baseURL,
			"capabilities": remoteTestCapabilities(),
		}
		for k, v := range extra {
			cfg[k] = v
		}
		raw, err := json.Marshal(cfg)
		if err != nil {
			t.Fatalf("marshal config: %v", err)
		}
		normalized, err := p.ValidateConfig(raw)
		if err != nil {
			t.Fatalf("ValidateConfig: %v", err)
		}
		tool, err := p.Build(tools.AgentSpec{AgentID: "a", Name: "n", ToolType: ToolTypeRemote, ToolConfig: normalized})
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		return tool
	}

	t.Run("unknown capability", func(t *testing.T) {
		var recorded []remoteRecordedRequest
		srv := newRemoteToolServer(t, http.StatusOK, `{"text":"ok"}`, &recorded)
		defer srv.Close()
		tool := makeTool(t, srv.URL, nil)
		if _, err := tool.Invoke(context.Background(), tools.Invocation{
			Capability: "fly",
			Arguments:  json.RawMessage(`{}`),
		}); err == nil || !strings.Contains(err.Error(), "fly") {
			t.Fatalf("unknown capability err = %v", err)
		}
		if len(recorded) != 0 {
			t.Errorf("server should not be called for unknown capability")
		}
	})

	t.Run("missing api key env", func(t *testing.T) {
		t.Setenv("MISSING_REMOTE_KEY_FOR_TEST", "")
		var hits int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			atomic.AddInt32(&hits, 1)
			_, _ = io.WriteString(w, `{"text":"ok"}`)
		}))
		defer srv.Close()
		tool := makeTool(t, srv.URL, map[string]any{"apiKeyEnv": "MISSING_REMOTE_KEY_FOR_TEST"})
		_, err := tool.Invoke(context.Background(), tools.Invocation{
			Capability: "get_status",
			Arguments:  json.RawMessage(`{}`),
		})
		if err == nil || !strings.Contains(err.Error(), "MISSING_REMOTE_KEY_FOR_TEST") {
			t.Fatalf("missing key err = %v", err)
		}
		if atomic.LoadInt32(&hits) != 0 {
			t.Errorf("server should not be called when api key env missing")
		}
	})

	t.Run("invalid arguments JSON", func(t *testing.T) {
		var recorded []remoteRecordedRequest
		srv := newRemoteToolServer(t, http.StatusOK, `{"text":"ok"}`, &recorded)
		defer srv.Close()
		tool := makeTool(t, srv.URL, nil)
		if _, err := tool.Invoke(context.Background(), tools.Invocation{
			Capability: "get_status",
			Arguments:  json.RawMessage(`not-json`),
		}); err == nil {
			t.Fatal("invalid arguments JSON should fail")
		}
	})

	t.Run("non-2xx", func(t *testing.T) {
		var recorded []remoteRecordedRequest
		srv := newRemoteToolServer(t, http.StatusServiceUnavailable, "robot offline", &recorded)
		defer srv.Close()
		tool := makeTool(t, srv.URL, nil)
		_, err := tool.Invoke(context.Background(), tools.Invocation{
			Capability: "get_status",
			Arguments:  json.RawMessage(`{}`),
		})
		if err == nil || !strings.Contains(err.Error(), "503") || !strings.Contains(err.Error(), "robot offline") {
			t.Fatalf("non-2xx err = %v", err)
		}
	})

	t.Run("non-JSON response", func(t *testing.T) {
		var recorded []remoteRecordedRequest
		srv := newRemoteToolServer(t, http.StatusOK, "not-json", &recorded)
		defer srv.Close()
		tool := makeTool(t, srv.URL, nil)
		_, err := tool.Invoke(context.Background(), tools.Invocation{
			Capability: "get_status",
			Arguments:  json.RawMessage(`{}`),
		})
		if err == nil || !strings.Contains(err.Error(), "JSON") {
			t.Fatalf("invalid JSON response err = %v", err)
		}
	})

	t.Run("empty response", func(t *testing.T) {
		var recorded []remoteRecordedRequest
		srv := newRemoteToolServer(t, http.StatusOK, `{}`, &recorded)
		defer srv.Close()
		tool := makeTool(t, srv.URL, nil)
		_, err := tool.Invoke(context.Background(), tools.Invocation{
			Capability: "get_status",
			Arguments:  json.RawMessage(`{}`),
		})
		if err == nil || !strings.Contains(err.Error(), "为空") {
			t.Fatalf("empty response err = %v", err)
		}
	})

	t.Run("data only response", func(t *testing.T) {
		var recorded []remoteRecordedRequest
		srv := newRemoteToolServer(t, http.StatusOK, `{"text":"","data":{"ok":true}}`, &recorded)
		defer srv.Close()
		tool := makeTool(t, srv.URL, nil)
		res, err := tool.Invoke(context.Background(), tools.Invocation{
			Capability: "get_status",
			Arguments:  json.RawMessage(`{}`),
		})
		if err != nil {
			t.Fatalf("data-only response should succeed: %v", err)
		}
		if res.Text != "" || !json.Valid(res.Data) || !strings.Contains(string(res.Data), `"ok":true`) {
			t.Fatalf("data-only result = %+v", res)
		}
	})

	t.Run("response too large", func(t *testing.T) {
		var recorded []remoteRecordedRequest
		big := `{"text":"` + strings.Repeat("a", remoteMaxResponseBytes+100) + `"}`
		srv := newRemoteToolServer(t, http.StatusOK, big, &recorded)
		defer srv.Close()
		tool := makeTool(t, srv.URL, nil)
		_, err := tool.Invoke(context.Background(), tools.Invocation{
			Capability: "get_status",
			Arguments:  json.RawMessage(`{}`),
		})
		if err == nil || !strings.Contains(err.Error(), "限制") {
			t.Fatalf("oversized response err = %v", err)
		}
	})
}

func TestRemoteInvokeTimeoutAndCancel(t *testing.T) {
	p := NewRemotePlugin()
	makeTool := func(t *testing.T, baseURL string, timeoutSeconds int) tools.Tool {
		t.Helper()
		raw, err := json.Marshal(map[string]any{
			"baseUrl":        baseURL,
			"timeoutSeconds": timeoutSeconds,
			"capabilities":   remoteTestCapabilities(),
		})
		if err != nil {
			t.Fatalf("marshal config: %v", err)
		}
		normalized, err := p.ValidateConfig(raw)
		if err != nil {
			t.Fatalf("ValidateConfig: %v", err)
		}
		tool, err := p.Build(tools.AgentSpec{AgentID: "a", Name: "n", ToolType: ToolTypeRemote, ToolConfig: normalized})
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		return tool
	}

	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(3 * time.Second):
		}
	}))
	defer slow.Close()

	t.Run("timeout", func(t *testing.T) {
		tool := makeTool(t, slow.URL, 1)
		start := time.Now()
		_, err := tool.Invoke(context.Background(), tools.Invocation{
			Capability: "get_status",
			Arguments:  json.RawMessage(`{}`),
		})
		elapsed := time.Since(start)
		if err == nil || !strings.Contains(err.Error(), "超时") {
			t.Fatalf("timeout err = %v", err)
		}
		if elapsed > 2500*time.Millisecond {
			t.Fatalf("timeout took %v, want < 2.5s", elapsed)
		}
	})

	t.Run("cancel", func(t *testing.T) {
		tool := makeTool(t, slow.URL, 30)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() {
			time.Sleep(150 * time.Millisecond)
			cancel()
		}()
		start := time.Now()
		_, err := tool.Invoke(ctx, tools.Invocation{
			Capability: "get_status",
			Arguments:  json.RawMessage(`{}`),
		})
		elapsed := time.Since(start)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancel err = %v, want context.Canceled", err)
		}
		if elapsed > 2*time.Second {
			t.Fatalf("cancel took %v, want < 2s", elapsed)
		}
	})
}
