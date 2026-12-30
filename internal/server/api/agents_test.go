package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"agentplatform/internal/store"
	"agentplatform/internal/tools"
)

func TestAgentsCRUD(t *testing.T) {
	a := newTestAPI(t)

	// 空列表返回 [] 而非 null。
	rec := a.do(http.MethodGet, "/api/agents", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list status = %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"agents":[]`) {
		t.Errorf("empty agents should marshal as []: %s", rec.Body.String())
	}

	// 创建。
	rec = a.do(http.MethodPost, "/api/agents", map[string]any{
		"name":             "产品经理",
		"role":             "产品经理",
		"responsibilities": "梳理需求与优先级",
		"systemPrompt":     "你是产品经理",
		"model":            "gpt-4o-mini",
		"temperature":      0.7,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status = %d: %s", rec.Code, rec.Body.String())
	}
	created := decodeBody[store.Agent](t, rec)
	if created.ID == "" || created.Name != "产品经理" || created.Role != "产品经理" ||
		created.Responsibilities != "梳理需求与优先级" || created.SystemPrompt != "你是产品经理" ||
		created.Model != "gpt-4o-mini" || created.Temperature != 0.7 {
		t.Fatalf("created agent mismatch: %+v", created)
	}
	if created.CreatedAt.IsZero() || created.UpdatedAt.IsZero() {
		t.Errorf("timestamps should be set: %+v", created)
	}

	// 列表。
	rec = a.do(http.MethodGet, "/api/agents", nil)
	list := decodeBody[agentsResponse](t, rec)
	if len(list.Agents) != 1 || list.Agents[0].ID != created.ID {
		t.Fatalf("agents list mismatch: %+v", list.Agents)
	}

	// 详情。
	rec = a.do(http.MethodGet, "/api/agents/"+created.ID, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get status = %d: %s", rec.Code, rec.Body.String())
	}
	got := decodeBody[store.Agent](t, rec)
	if got.ID != created.ID || got.Name != created.Name {
		t.Fatalf("get agent mismatch: %+v", got)
	}

	// 更新。
	rec = a.do(http.MethodPut, "/api/agents/"+created.ID, map[string]any{
		"name":             "产品负责人",
		"role":             "产品负责人",
		"responsibilities": "负责产品规划",
		"systemPrompt":     "你是产品负责人",
		"model":            "gpt-4o",
		"temperature":      0.3,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("update status = %d: %s", rec.Code, rec.Body.String())
	}
	updated := decodeBody[store.Agent](t, rec)
	if updated.ID != created.ID || updated.Name != "产品负责人" || updated.Role != "产品负责人" ||
		updated.Responsibilities != "负责产品规划" || updated.SystemPrompt != "你是产品负责人" ||
		updated.Model != "gpt-4o" || updated.Temperature != 0.3 {
		t.Fatalf("updated agent mismatch: %+v", updated)
	}

	// 更新后持久化。
	rec = a.do(http.MethodGet, "/api/agents/"+created.ID, nil)
	persisted := decodeBody[store.Agent](t, rec)
	if persisted.Name != "产品负责人" || persisted.Role != "产品负责人" {
		t.Fatalf("persisted agent mismatch: %+v", persisted)
	}

	// 删除。
	rec = a.do(http.MethodDelete, "/api/agents/"+created.ID, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete status = %d: %s", rec.Code, rec.Body.String())
	}
	if rec.Body.Len() != 0 {
		t.Errorf("delete body should be empty: %q", rec.Body.String())
	}
	assertErrorResponse(t, a.do(http.MethodGet, "/api/agents/"+created.ID, nil), http.StatusNotFound, ErrorCodeNotFound)
	assertErrorResponse(t, a.do(http.MethodDelete, "/api/agents/"+created.ID, nil), http.StatusNotFound, ErrorCodeNotFound)
}

func TestAgentValidationAndNotFound(t *testing.T) {
	a := newTestAPI(t)

	// 必填缺失。
	assertErrorResponse(t, a.do(http.MethodPost, "/api/agents", map[string]any{}), http.StatusBadRequest, ErrorCodeBadRequest)
	assertErrorResponse(t, a.do(http.MethodPost, "/api/agents", map[string]any{"name": "只有名称"}), http.StatusBadRequest, ErrorCodeBadRequest)
	assertErrorResponse(t, a.do(http.MethodPost, "/api/agents", map[string]any{"name": "  ", "role": "角色"}), http.StatusBadRequest, ErrorCodeBadRequest)
	assertErrorResponse(t, a.do(http.MethodPost, "/api/agents", map[string]any{"name": "名称", "role": " "}), http.StatusBadRequest, ErrorCodeBadRequest)
	// 非法 JSON。
	assertErrorResponse(t, a.do(http.MethodPost, "/api/agents", "{invalid"), http.StatusBadRequest, ErrorCodeBadRequest)

	agent := a.createAgent("测试负责人", "测试负责人")

	// PUT 校验。
	assertErrorResponse(t, a.do(http.MethodPut, "/api/agents/"+agent.ID, map[string]any{"name": "", "role": "角色"}), http.StatusBadRequest, ErrorCodeBadRequest)
	assertErrorResponse(t, a.do(http.MethodPut, "/api/agents/"+agent.ID, map[string]any{"name": "名称", "role": ""}), http.StatusBadRequest, ErrorCodeBadRequest)
	// PUT 不存在。
	assertErrorResponse(t, a.do(http.MethodPut, "/api/agents/not-exist", map[string]any{"name": "名称", "role": "角色"}), http.StatusNotFound, ErrorCodeNotFound)
	// GET 不存在。
	assertErrorResponse(t, a.do(http.MethodGet, "/api/agents/not-exist", nil), http.StatusNotFound, ErrorCodeNotFound)
}

func decodeToolConfig(t *testing.T, raw json.RawMessage) map[string]any {
	t.Helper()
	var cfg map[string]any
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("decode toolConfig %q: %v", raw, err)
	}
	return cfg
}

func TestToolTypesEndpoint(t *testing.T) {
	a := newTestAPI(t)

	rec := a.do(http.MethodGet, "/api/tool-types", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("tool-types status = %d: %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}

	body := decodeBody[toolTypesResponse](t, rec)
	wantTypes := []string{"cli", "http", "llm", "remote"}
	if len(body.ToolTypes) != len(wantTypes) {
		t.Fatalf("toolTypes len = %d, want %d: %+v", len(body.ToolTypes), len(wantTypes), body.ToolTypes)
	}
	byType := make(map[string]tools.Descriptor, len(body.ToolTypes))
	for i, d := range body.ToolTypes {
		if d.Type != wantTypes[i] {
			t.Errorf("toolTypes[%d].type = %q, want %q", i, d.Type, wantTypes[i])
		}
		byType[d.Type] = d
		if !d.Builtin {
			t.Errorf("descriptor %s should be builtin", d.Type)
		}
		if strings.TrimSpace(d.Label) == "" || strings.TrimSpace(d.Description) == "" {
			t.Errorf("descriptor %s missing label/description: %+v", d.Type, d)
		}
		if d.ConfigFields == nil || d.Presets == nil || d.Capabilities == nil {
			t.Errorf("descriptor %s arrays should be non-nil: %+v", d.Type, d)
		}
		if len(d.DefaultConfig) == 0 || d.DefaultConfig[0] != '{' {
			t.Errorf("descriptor %s defaultConfig should be JSON object: %s", d.Type, d.DefaultConfig)
		}
	}

	// 原始 JSON 输出中 descriptor 的 config/preset.Config 必须是对象而非字符串。
	var rawBody struct {
		ToolTypes []struct {
			Type          string           `json:"type"`
			DefaultConfig map[string]any   `json:"defaultConfig"`
			Presets       []map[string]any `json:"presets"`
		} `json:"toolTypes"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &rawBody); err != nil {
		t.Fatalf("unmarshal tool-types raw body: %v (%s)", err, rec.Body.String())
	}
	for _, rawType := range rawBody.ToolTypes {
		if rawType.DefaultConfig == nil {
			t.Errorf("descriptor %s defaultConfig should be JSON object in response", rawType.Type)
		}
		for _, preset := range rawType.Presets {
			if _, ok := preset["config"].(map[string]any); !ok {
				t.Errorf("descriptor %s preset %v config should be JSON object, got %T", rawType.Type, preset["name"], preset["config"])
			}
		}
	}

	// llm：无配置字段，consult 能力。
	llmDesc := byType["llm"]
	if len(llmDesc.ConfigFields) != 0 {
		t.Errorf("llm configFields = %+v, want empty", llmDesc.ConfigFields)
	}
	if len(llmDesc.Capabilities) != 1 || llmDesc.Capabilities[0].Name != "consult" {
		t.Fatalf("llm capabilities = %+v, want consult", llmDesc.Capabilities)
	}
	if llmDesc.Capabilities[0].InputSchema["type"] != "object" {
		t.Errorf("llm consult schema = %+v", llmDesc.Capabilities[0].InputSchema)
	}

	// cli：Codex/Trae 预设与配置字段。
	cliDesc := byType["cli"]
	if len(cliDesc.Presets) != 2 {
		t.Fatalf("cli presets len = %d, want 2: %+v", len(cliDesc.Presets), cliDesc.Presets)
	}
	presets := map[string]map[string]any{}
	for _, p := range cliDesc.Presets {
		presets[p.Name] = decodeToolConfig(t, p.Config)
	}
	codex, ok := presets["Codex CLI"]
	if !ok {
		t.Fatalf("missing Codex CLI preset: %+v", cliDesc.Presets)
	}
	if codex["command"] != "codex" || codex["promptMode"] != "stdin" || codex["timeoutSeconds"] != float64(120) {
		t.Errorf("Codex CLI preset mismatch: %+v", codex)
	}
	codexArgs, ok := codex["args"].([]any)
	if !ok || len(codexArgs) != 2 || codexArgs[0] != "exec" || codexArgs[1] != "--skip-git-repo-check" {
		t.Errorf("Codex CLI args mismatch: %+v", codex["args"])
	}
	trae, ok := presets["Trae CLI"]
	if !ok {
		t.Fatalf("missing Trae CLI preset: %+v", cliDesc.Presets)
	}
	if trae["command"] != "trae" || trae["promptMode"] != "stdin" || trae["timeoutSeconds"] != float64(120) {
		t.Errorf("Trae CLI preset mismatch: %+v", trae)
	}
	if args, ok := trae["args"].([]any); !ok || len(args) != 0 {
		t.Errorf("Trae CLI args should be empty array: %+v", trae["args"])
	}
	cliFields := map[string]tools.ConfigField{}
	for _, f := range cliDesc.ConfigFields {
		cliFields[f.Key] = f
	}
	for _, key := range []string{"command", "args", "promptMode", "workdir", "timeoutSeconds", "env"} {
		if _, ok := cliFields[key]; !ok {
			t.Errorf("cli configFields missing %q: %+v", key, cliDesc.ConfigFields)
		}
	}
	if !cliFields["command"].Required {
		t.Error("cli command field should be required")
	}
	if cliFields["promptMode"].Kind != "select" || len(cliFields["promptMode"].Options) != 2 {
		t.Errorf("cli promptMode field = %+v", cliFields["promptMode"])
	}
	if len(cliDesc.Capabilities) != 1 || cliDesc.Capabilities[0].Name != "consult" {
		t.Errorf("cli capabilities = %+v", cliDesc.Capabilities)
	}

	// http：配置字段与 consult 能力。
	httpDesc := byType["http"]
	httpFields := map[string]tools.ConfigField{}
	for _, f := range httpDesc.ConfigFields {
		httpFields[f.Key] = f
	}
	for _, key := range []string{"baseUrl", "model", "apiKeyEnv", "timeoutSeconds", "temperature"} {
		if _, ok := httpFields[key]; !ok {
			t.Errorf("http configFields missing %q", key)
		}
	}
	if !httpFields["baseUrl"].Required || !httpFields["model"].Required {
		t.Errorf("http baseUrl/model should be required: %+v", httpDesc.ConfigFields)
	}
	if len(httpDesc.Capabilities) != 1 || httpDesc.Capabilities[0].Name != "consult" {
		t.Errorf("http capabilities = %+v", httpDesc.Capabilities)
	}

	// remote：配置驱动 capabilities，描述符默认能力为空，配置字段含 capabilities。
	remoteDesc := byType["remote"]
	if len(remoteDesc.Capabilities) != 0 {
		t.Errorf("remote descriptor capabilities should be empty: %+v", remoteDesc.Capabilities)
	}
	remoteFields := map[string]tools.ConfigField{}
	for _, f := range remoteDesc.ConfigFields {
		remoteFields[f.Key] = f
	}
	for _, key := range []string{"baseUrl", "invokePath", "apiKeyEnv", "timeoutSeconds", "capabilities"} {
		if _, ok := remoteFields[key]; !ok {
			t.Errorf("remote configFields missing %q", key)
		}
	}
	if !remoteFields["baseUrl"].Required || !remoteFields["capabilities"].Required {
		t.Errorf("remote baseUrl/capabilities should be required: %+v", remoteDesc.ConfigFields)
	}
	if remoteFields["capabilities"].Kind != tools.ConfigFieldKindJSON {
		t.Errorf("remote capabilities kind = %q, want json", remoteFields["capabilities"].Kind)
	}
}

func TestToolTypesNotImplementedWithoutRegistry(t *testing.T) {
	a := newTestAPIWith(t, func(d *Deps) { d.Tools = nil })

	rec := a.do(http.MethodGet, "/api/tool-types", nil)
	assertErrorResponse(t, rec, http.StatusNotImplemented, ErrorCodeNotImplemented)

	// 非 llm 类型统一 501。
	assertErrorResponse(t,
		a.do(http.MethodPost, "/api/agents", map[string]any{
			"name": "工具", "role": "角色", "toolType": "cli", "toolConfig": map[string]any{"command": "codex"},
		}),
		http.StatusNotImplemented, ErrorCodeNotImplemented,
	)
	// llm 但带非空配置也 501。
	assertErrorResponse(t,
		a.do(http.MethodPost, "/api/agents", map[string]any{
			"name": "工具", "role": "角色", "toolType": "llm", "toolConfig": map[string]any{"model": "x"},
		}),
		http.StatusNotImplemented, ErrorCodeNotImplemented,
	)
	// 默认 llm + 空配置仍可用。
	rec = a.do(http.MethodPost, "/api/agents", map[string]any{"name": "默认工具", "role": "角色"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create default agent without registry status = %d: %s", rec.Code, rec.Body.String())
	}
	created := decodeBody[store.Agent](t, rec)
	if created.ToolType != "llm" || string(created.ToolConfig) != "{}" {
		t.Fatalf("created agent tool fields = (%q, %s), want (llm, {})", created.ToolType, created.ToolConfig)
	}
}

func TestAgentToolDefaultsAndPersistence(t *testing.T) {
	a := newTestAPI(t)

	// 默认 toolType=llm、toolConfig={}。
	rec := a.do(http.MethodPost, "/api/agents", map[string]any{"name": "默认工具", "role": "成员"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create default status = %d: %s", rec.Code, rec.Body.String())
	}
	created := decodeBody[store.Agent](t, rec)
	if created.ToolType != "llm" || string(created.ToolConfig) != "{}" {
		t.Fatalf("default agent tool fields = (%q, %s), want (llm, {})", created.ToolType, created.ToolConfig)
	}

	// 创建 cli（Codex 预设配置）。
	cliConfig := map[string]any{
		"command":        "codex",
		"args":           []string{"exec", "--skip-git-repo-check"},
		"promptMode":     "stdin",
		"timeoutSeconds": 120,
	}
	rec = a.do(http.MethodPost, "/api/agents", map[string]any{
		"name":             "Codex 工具",
		"role":             "外部编码工具",
		"responsibilities": "调用 Codex CLI 给出编码建议",
		"toolType":         "cli",
		"toolConfig":       cliConfig,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create cli status = %d: %s", rec.Code, rec.Body.String())
	}
	cliAgent := decodeBody[store.Agent](t, rec)
	if cliAgent.ToolType != "cli" {
		t.Fatalf("cli agent toolType = %q, want cli", cliAgent.ToolType)
	}
	cliCfg := decodeToolConfig(t, cliAgent.ToolConfig)
	if cliCfg["command"] != "codex" || cliCfg["promptMode"] != "stdin" || cliCfg["timeoutSeconds"] != float64(120) {
		t.Fatalf("cli agent toolConfig = %s", cliAgent.ToolConfig)
	}
	args, ok := cliCfg["args"].([]any)
	if !ok || len(args) != 2 || args[0] != "exec" || args[1] != "--skip-git-repo-check" {
		t.Fatalf("cli agent args = %+v", cliCfg["args"])
	}
	if cliCfg["workdir"] != nil || cliCfg["env"] != nil {
		t.Errorf("optional cli fields should be omitted when empty: %s", cliAgent.ToolConfig)
	}

	// GET 读取已持久化字段。
	rec = a.do(http.MethodGet, "/api/agents/"+cliAgent.ID, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get cli agent status = %d: %s", rec.Code, rec.Body.String())
	}
	persistedCLI := decodeBody[store.Agent](t, rec)
	if persistedCLI.ToolType != "cli" {
		t.Fatalf("persisted cli toolType = %q", persistedCLI.ToolType)
	}
	if got := decodeToolConfig(t, persistedCLI.ToolConfig); got["command"] != "codex" {
		t.Fatalf("persisted cli toolConfig = %s", persistedCLI.ToolConfig)
	}

	// PUT 改为 http 配置。
	rec = a.do(http.MethodPut, "/api/agents/"+cliAgent.ID, map[string]any{
		"name":        "Codex 工具",
		"role":        "模型服务工具",
		"model":       "gpt-4o-mini",
		"temperature": 0.2,
		"toolType":    "http",
		"toolConfig": map[string]any{
			"baseUrl":        "https://example.com/v1/",
			"model":          "gpt-4o-mini",
			"apiKeyEnv":      "MY_HTTP_KEY",
			"timeoutSeconds": 60,
			"temperature":    0.5,
		},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("update http status = %d: %s", rec.Code, rec.Body.String())
	}
	httpAgent := decodeBody[store.Agent](t, rec)
	if httpAgent.ToolType != "http" {
		t.Fatalf("updated toolType = %q, want http", httpAgent.ToolType)
	}
	httpCfg := decodeToolConfig(t, httpAgent.ToolConfig)
	if httpCfg["baseUrl"] != "https://example.com/v1" || httpCfg["model"] != "gpt-4o-mini" ||
		httpCfg["apiKeyEnv"] != "MY_HTTP_KEY" || httpCfg["timeoutSeconds"] != float64(60) || httpCfg["temperature"] != 0.5 {
		t.Fatalf("updated http toolConfig = %s", httpAgent.ToolConfig)
	}
	rec = a.do(http.MethodGet, "/api/agents/"+cliAgent.ID, nil)
	persistedHTTP := decodeBody[store.Agent](t, rec)
	if persistedHTTP.ToolType != "http" {
		t.Fatalf("persisted http toolType = %q, want http", persistedHTTP.ToolType)
	}
	if got := decodeToolConfig(t, persistedHTTP.ToolConfig); got["baseUrl"] != "https://example.com/v1" {
		t.Fatalf("persisted http toolConfig = %s", persistedHTTP.ToolConfig)
	}

	// PUT 省略 toolType/toolConfig 时回到默认 llm/{}。
	rec = a.do(http.MethodPut, "/api/agents/"+cliAgent.ID, map[string]any{
		"name": "Codex 工具",
		"role": "成员",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("update back to default status = %d: %s", rec.Code, rec.Body.String())
	}
	backToDefault := decodeBody[store.Agent](t, rec)
	if backToDefault.ToolType != "llm" || string(backToDefault.ToolConfig) != "{}" {
		t.Fatalf("reset agent tool fields = (%q, %s), want (llm, {})", backToDefault.ToolType, backToDefault.ToolConfig)
	}

	// remote 合法配置（能力声明驱动）。
	remoteConfig := map[string]any{
		"baseUrl":        "http://127.0.0.1:9100/",
		"invokePath":     "/api/tools",
		"timeoutSeconds": 30,
		"capabilities": []map[string]any{
			{
				"name":        "get_status",
				"description": "获取机器人当前状态",
				"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
			},
			{
				"name":        "perform_skill",
				"description": "让机器人执行指定技能",
				"inputSchema": map[string]any{
					"type":       "object",
					"properties": map[string]any{"skill": map[string]any{"type": "string"}},
					"required":   []string{"skill"},
				},
			},
		},
	}
	rec = a.do(http.MethodPost, "/api/agents", map[string]any{
		"name": "机器人工具", "role": "机器人", "toolType": "remote", "toolConfig": remoteConfig,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create remote status = %d: %s", rec.Code, rec.Body.String())
	}
	remoteAgent := decodeBody[store.Agent](t, rec)
	if remoteAgent.ToolType != "remote" {
		t.Fatalf("remote agent toolType = %q, want remote", remoteAgent.ToolType)
	}
	remoteCfg := decodeToolConfig(t, remoteAgent.ToolConfig)
	if remoteCfg["baseUrl"] != "http://127.0.0.1:9100" || remoteCfg["invokePath"] != "/api/tools" || remoteCfg["timeoutSeconds"] != float64(30) {
		t.Fatalf("remote agent toolConfig = %s", remoteAgent.ToolConfig)
	}
	caps, ok := remoteCfg["capabilities"].([]any)
	if !ok || len(caps) != 2 {
		t.Fatalf("remote agent capabilities = %+v", remoteCfg["capabilities"])
	}
	firstCap, ok := caps[0].(map[string]any)
	if !ok || firstCap["name"] != "get_status" {
		t.Fatalf("remote capability[0] = %+v", caps[0])
	}

	// 列表接口返回两字段。
	rec = a.do(http.MethodGet, "/api/agents", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list status = %d", rec.Code)
	}
	rawList := rec.Body.String()
	if !strings.Contains(rawList, `"toolType"`) || !strings.Contains(rawList, `"toolConfig"`) {
		t.Fatalf("agents list should include tool fields: %s", rawList)
	}
	list := decodeBody[agentsResponse](t, rec)
	foundRemote := false
	for _, ag := range list.Agents {
		if ag.ID == remoteAgent.ID {
			foundRemote = true
			if ag.ToolType != "remote" || len(ag.ToolConfig) == 0 {
				t.Errorf("listed remote agent tool fields mismatch: %+v", ag)
			}
		}
	}
	if !foundRemote {
		t.Fatal("remote agent not found in list")
	}
}

func TestAgentToolValidationErrors(t *testing.T) {
	a := newTestAPI(t)
	bodyWithTool := func(toolType string, toolConfig any) map[string]any {
		return map[string]any{
			"name":       "工具 Agent",
			"role":       "工具角色",
			"toolType":   toolType,
			"toolConfig": toolConfig,
		}
	}

	cases := []struct {
		name    string
		body    any
		wantMsg string
	}{
		{
			name:    "unknown tool type",
			body:    bodyWithTool("robot-unknown", map[string]any{}),
			wantMsg: "未知的工具类型",
		},
		{
			name:    "unknown tool type without config",
			body:    map[string]any{"name": "工具 Agent", "role": "工具角色", "toolType": "robot-unknown"},
			wantMsg: "未知的工具类型",
		},
		{
			name:    "llm with non-empty config",
			body:    bodyWithTool("llm", map[string]any{"model": "gpt-4o"}),
			wantMsg: "llm",
		},
		{
			name:    "llm with non-object config",
			body:    bodyWithTool("llm", []string{"x"}),
			wantMsg: "llm",
		},
		{
			name:    "cli missing command",
			body:    bodyWithTool("cli", map[string]any{}),
			wantMsg: "command",
		},
		{
			name:    "cli unknown config field",
			body:    bodyWithTool("cli", map[string]any{"command": "codex", "unknown": true}),
			wantMsg: "unknown",
		},
		{
			name:    "cli invalid prompt mode",
			body:    bodyWithTool("cli", map[string]any{"command": "codex", "promptMode": "env"}),
			wantMsg: "promptMode",
		},
		{
			name:    "cli arg mode missing placeholder",
			body:    bodyWithTool("cli", map[string]any{"command": "codex", "promptMode": "arg", "args": []string{"--ask"}}),
			wantMsg: "{{prompt}}",
		},
		{
			name:    "cli timeout too small",
			body:    bodyWithTool("cli", map[string]any{"command": "codex", "timeoutSeconds": 0}),
			wantMsg: "timeoutSeconds",
		},
		{
			name:    "cli timeout too large",
			body:    bodyWithTool("cli", map[string]any{"command": "codex", "timeoutSeconds": 601}),
			wantMsg: "timeoutSeconds",
		},
		{
			name:    "cli env non-string value",
			body:    bodyWithTool("cli", map[string]any{"command": "codex", "env": map[string]any{"A": 1}}),
			wantMsg: "env",
		},
		{
			name:    "cli args wrong type",
			body:    bodyWithTool("cli", map[string]any{"command": "codex", "args": "exec"}),
			wantMsg: "args",
		},
		{
			name:    "http invalid scheme",
			body:    bodyWithTool("http", map[string]any{"baseUrl": "ftp://example.com/v1", "model": "m"}),
			wantMsg: "http",
		},
		{
			name:    "http missing model",
			body:    bodyWithTool("http", map[string]any{"baseUrl": "https://example.com/v1"}),
			wantMsg: "model",
		},
		{
			name:    "http temperature out of range",
			body:    bodyWithTool("http", map[string]any{"baseUrl": "https://example.com/v1", "model": "m", "temperature": 2.5}),
			wantMsg: "temperature",
		},
		{
			name:    "remote missing capabilities",
			body:    bodyWithTool("remote", map[string]any{"baseUrl": "http://127.0.0.1:9000"}),
			wantMsg: "capabilities",
		},
		{
			name:    "remote empty capabilities",
			body:    bodyWithTool("remote", map[string]any{"baseUrl": "http://127.0.0.1:9000", "capabilities": []any{}}),
			wantMsg: "capabilities",
		},
		{
			name: "remote invalid capability name",
			body: bodyWithTool("remote", map[string]any{
				"baseUrl": "http://127.0.0.1:9000",
				"capabilities": []map[string]any{
					{"name": "bad name", "description": "x", "inputSchema": map[string]any{}},
				},
			}),
			wantMsg: "capabilities",
		},
		{
			name: "remote duplicate capability names",
			body: bodyWithTool("remote", map[string]any{
				"baseUrl": "http://127.0.0.1:9000",
				"capabilities": []map[string]any{
					{"name": "get_status", "inputSchema": map[string]any{}},
					{"name": "get_status", "inputSchema": map[string]any{}},
				},
			}),
			wantMsg: "重复",
		},
		{
			name: "remote inputSchema not object",
			body: bodyWithTool("remote", map[string]any{
				"baseUrl": "http://127.0.0.1:9000",
				"capabilities": []map[string]any{
					{"name": "get_status", "description": "x", "inputSchema": "not-object"},
				},
			}),
			wantMsg: "inputSchema",
		},
		{
			name:    "remote bad baseUrl",
			body:    bodyWithTool("remote", map[string]any{"baseUrl": "ftp://127.0.0.1:9000", "capabilities": []map[string]any{{"name": "get_status", "inputSchema": map[string]any{}}}}),
			wantMsg: "baseUrl",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := assertErrorResponse(t, a.do(http.MethodPost, "/api/agents", tc.body), http.StatusBadRequest, ErrorCodeBadRequest)
			if tc.wantMsg != "" && !strings.Contains(env.Error.Message, tc.wantMsg) {
				t.Errorf("error message %q should contain %q", env.Error.Message, tc.wantMsg)
			}
		})
	}

	// toolConfig 不是合法对象（字符串）时返回 400。
	rawInvalid := `{"name":"工具 Agent","role":"工具角色","toolType":"cli","toolConfig":"oops"}`
	assertErrorResponse(t, a.do(http.MethodPost, "/api/agents", rawInvalid), http.StatusBadRequest, ErrorCodeBadRequest)

	// 失败的创建不应落库。
	list := decodeBody[agentsResponse](t, a.do(http.MethodGet, "/api/agents", nil))
	if len(list.Agents) != 0 {
		t.Fatalf("invalid agent creations persisted %d agents: %+v", len(list.Agents), list.Agents)
	}

	// PUT 非法配置同样 400，且不改变原有字段。
	agent := a.createAgent("正常 Agent", "角色")
	assertErrorResponse(t,
		a.do(http.MethodPut, "/api/agents/"+agent.ID, bodyWithTool("cli", map[string]any{"command": "codex", "promptMode": "arg", "args": []string{"--no-prompt"}})),
		http.StatusBadRequest, ErrorCodeBadRequest,
	)
	assertErrorResponse(t,
		a.do(http.MethodPut, "/api/agents/"+agent.ID, bodyWithTool("unknown-type", map[string]any{})),
		http.StatusBadRequest, ErrorCodeBadRequest,
	)
	persisted := decodeBody[store.Agent](t, a.do(http.MethodGet, "/api/agents/"+agent.ID, nil))
	if persisted.ToolType != "llm" || string(persisted.ToolConfig) != "{}" {
		t.Fatalf("failed update changed tool fields: (%q, %s)", persisted.ToolType, persisted.ToolConfig)
	}
}
