package tools_test

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"

	"agentplatform/internal/tools"
)

// echoPlugin 是测试用自定义插件：仅实现 SPI 即可被注册、列举、校验、构建与调用。
type echoPlugin struct{}

func (echoPlugin) Descriptor() tools.Descriptor {
	return tools.Descriptor{
		Type:          "echo",
		Label:         "回显插件",
		Description:   "测试用自定义能力插件",
		ConfigFields:  []tools.ConfigField{{Key: "prefix", Label: "前缀", Kind: tools.ConfigFieldKindString}},
		DefaultConfig: json.RawMessage(`{"prefix":"echo:"}`),
		Capabilities: []tools.Capability{{
			Name:        "echo",
			Description: "回显输入文本",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{"text": map[string]any{"type": "string"}},
				"required":   []string{"text"},
			},
		}},
	}
}

func (echoPlugin) ValidateConfig(raw json.RawMessage) (json.RawMessage, error) {
	var cfg struct {
		Prefix string `json:"prefix"`
	}
	if err := tools.DecodeConfig(raw, &cfg); err != nil {
		return nil, err
	}
	if cfg.Prefix == "" {
		cfg.Prefix = "echo:"
	}
	return tools.MarshalConfig(cfg)
}

func (echoPlugin) Build(spec tools.AgentSpec) (tools.Tool, error) {
	var cfg struct {
		Prefix string `json:"prefix"`
	}
	if err := tools.DecodeConfig(spec.ToolConfig, &cfg); err != nil {
		return nil, err
	}
	if cfg.Prefix == "" {
		cfg.Prefix = "echo:"
	}
	return &echoTool{prefix: cfg.Prefix, spec: spec}, nil
}

type echoTool struct {
	prefix string
	spec   tools.AgentSpec
}

func (t *echoTool) Capabilities() []tools.Capability {
	return echoPlugin{}.Descriptor().Capabilities
}

func (t *echoTool) Invoke(ctx context.Context, req tools.Invocation) (tools.Result, error) {
	if err := ctx.Err(); err != nil {
		return tools.Result{}, err
	}
	if req.Capability != "echo" {
		return tools.Result{}, fmt.Errorf("不支持的能力 %q", req.Capability)
	}
	var args struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(req.Arguments, &args); err != nil {
		return tools.Result{}, err
	}
	return tools.Result{Text: t.prefix + args.Text + "|" + t.spec.Name + "|" + req.Context.Topic}, nil
}

type simplePlugin struct {
	typ string
}

func (p simplePlugin) Descriptor() tools.Descriptor {
	return tools.Descriptor{Type: p.typ, Label: p.typ, Description: p.typ + " plugin"}
}

func (p simplePlugin) ValidateConfig(json.RawMessage) (json.RawMessage, error) {
	return json.RawMessage("{}"), nil
}

func (p simplePlugin) Build(tools.AgentSpec) (tools.Tool, error) {
	return &noopTool{}, nil
}

type noopTool struct{}

func (n *noopTool) Capabilities() []tools.Capability { return nil }

func (n *noopTool) Invoke(context.Context, tools.Invocation) (tools.Result, error) {
	return tools.Result{}, nil
}

type emptyTypePlugin struct{}

func (emptyTypePlugin) Descriptor() tools.Descriptor {
	return tools.Descriptor{Type: "  "}
}

func (emptyTypePlugin) ValidateConfig(json.RawMessage) (json.RawMessage, error) {
	return json.RawMessage("{}"), nil
}

func (emptyTypePlugin) Build(tools.AgentSpec) (tools.Tool, error) { return &noopTool{}, nil }

func TestRegistryRegisterListBuildInvokeCustomPlugin(t *testing.T) {
	r := tools.NewRegistry()
	if got := r.List(); got == nil || len(got) != 0 {
		t.Fatalf("empty registry List = %#v, want non-nil empty slice", got)
	}
	if err := r.Register(echoPlugin{}); err != nil {
		t.Fatalf("Register echo plugin: %v", err)
	}

	p, ok := r.Get("echo")
	if !ok || p == nil {
		t.Fatal("Get(echo) should return registered plugin")
	}
	list := r.List()
	if len(list) != 1 || list[0].Type != "echo" || list[0].Label != "回显插件" {
		t.Fatalf("List = %+v", list)
	}

	normalized, err := r.ValidateConfig("echo", json.RawMessage(`{"prefix":"p-"}`))
	if err != nil {
		t.Fatalf("ValidateConfig: %v", err)
	}
	if string(normalized) != `{"prefix":"p-"}` {
		t.Fatalf("normalized config = %s", normalized)
	}

	tool, err := r.Build(tools.AgentSpec{Name: "回显助手", ToolType: "echo", ToolConfig: normalized})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	caps := tool.Capabilities()
	if len(caps) != 1 || caps[0].Name != "echo" {
		t.Fatalf("Capabilities = %+v", caps)
	}
	res, err := tool.Invoke(context.Background(), tools.Invocation{
		Capability: "echo",
		Arguments:  json.RawMessage(`{"text":"hello"}`),
		Context:    tools.CallContext{Topic: "自定义插件验证"},
	})
	if err != nil {
		t.Fatalf("Invoke: %v", err)
	}
	if res.Text != "p-hello|回显助手|自定义插件验证" {
		t.Fatalf("result text = %q", res.Text)
	}
}

func TestRegistryRegisterErrors(t *testing.T) {
	r := tools.NewRegistry()
	if err := r.Register(nil); err == nil {
		t.Fatal("Register(nil) should fail")
	}
	if err := r.Register(emptyTypePlugin{}); err == nil {
		t.Fatal("Register plugin with empty type should fail")
	}
	if err := r.Register(echoPlugin{}); err != nil {
		t.Fatalf("first Register(echo): %v", err)
	}
	if err := r.Register(echoPlugin{}); err == nil {
		t.Fatal("duplicate Register(echo) should fail")
	}
	if err := r.Register(simplePlugin{typ: "echo"}); err == nil {
		t.Fatal("duplicate type Register should fail")
	}
}

func TestRegistryUnknownOperations(t *testing.T) {
	r := tools.NewRegistry()
	if _, ok := r.Get("missing"); ok {
		t.Fatal("Get(missing) should be false")
	}
	if _, err := r.ValidateConfig("missing", nil); err == nil || !strings.Contains(err.Error(), "未知的工具类型") {
		t.Fatalf("ValidateConfig unknown err = %v", err)
	}
	if _, err := r.Build(tools.AgentSpec{ToolType: "missing"}); err == nil || !strings.Contains(err.Error(), "未知的工具类型") {
		t.Fatalf("Build unknown err = %v", err)
	}
	// 空类型默认按 llm 处理；未注册时仍报未知。
	if _, err := r.ValidateConfig("", nil); err == nil || !strings.Contains(err.Error(), `"llm"`) {
		t.Fatalf("ValidateConfig empty type err = %v", err)
	}
	if _, err := r.Build(tools.AgentSpec{}); err == nil || !strings.Contains(err.Error(), `"llm"`) {
		t.Fatalf("Build empty type err = %v", err)
	}
}

func TestRegistryListSortsAndNormalizesDescriptors(t *testing.T) {
	r := tools.NewRegistry()
	for _, typ := range []string{"zeta", "echo", "alpha"} {
		if err := r.Register(simplePlugin{typ: typ}); err != nil {
			t.Fatalf("Register(%s): %v", typ, err)
		}
	}
	list := r.List()
	gotTypes := make([]string, 0, len(list))
	for _, d := range list {
		gotTypes = append(gotTypes, d.Type)
		if d.ConfigFields == nil || d.Presets == nil || d.Capabilities == nil {
			t.Errorf("descriptor %s arrays should be non-nil: %+v", d.Type, d)
		}
		if string(d.DefaultConfig) != "{}" {
			t.Errorf("descriptor %s defaultConfig = %s, want {}", d.Type, d.DefaultConfig)
		}
	}
	wantTypes := []string{"alpha", "echo", "zeta"}
	if !reflect.DeepEqual(gotTypes, wantTypes) {
		t.Fatalf("List order = %v, want %v", gotTypes, wantTypes)
	}

	raw, err := json.Marshal(list)
	if err != nil {
		t.Fatalf("marshal list: %v", err)
	}
	for _, frag := range []string{`"configFields":[]`, `"presets":[]`, `"capabilities":[]`, `"defaultConfig":{}`} {
		if !strings.Contains(string(raw), frag) {
			t.Errorf("marshaled descriptor list should contain %s, got %s", frag, raw)
		}
	}

	// 默认能力 InputSchema 为空时归一化为对象 schema。
	r2 := tools.NewRegistry()
	if err := r2.Register(capabilitylessInputSchemaPlugin{}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	l2 := r2.List()
	if len(l2) != 1 || l2[0].Capabilities[0].InputSchema["type"] != "object" {
		t.Fatalf("normalized capability schema = %+v", l2)
	}
}

type capabilitylessInputSchemaPlugin struct{}

func (capabilitylessInputSchemaPlugin) Descriptor() tools.Descriptor {
	return tools.Descriptor{
		Type:         "schema-fallback",
		Capabilities: []tools.Capability{{Name: "ping", Description: "ping"}},
	}
}

func (capabilitylessInputSchemaPlugin) ValidateConfig(json.RawMessage) (json.RawMessage, error) {
	return json.RawMessage("{}"), nil
}

func (capabilitylessInputSchemaPlugin) Build(tools.AgentSpec) (tools.Tool, error) {
	return &noopTool{}, nil
}

func TestRegistryValidateConfigWrapsErrors(t *testing.T) {
	r := tools.NewRegistry()
	if err := r.Register(echoPlugin{}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	if _, err := r.ValidateConfig("echo", json.RawMessage(`{"unknown":1}`)); err == nil {
		t.Fatal("unknown config field should fail")
	} else if !strings.Contains(err.Error(), `"echo"`) || !strings.Contains(err.Error(), "unknown") {
		t.Fatalf("error should identify type and field: %v", err)
	}
	// 空配置按 {} 处理并规范化为默认前缀。
	normalized, err := r.ValidateConfig("echo", nil)
	if err != nil {
		t.Fatalf("ValidateConfig(nil): %v", err)
	}
	if string(normalized) != `{"prefix":"echo:"}` {
		t.Fatalf("normalized = %s", normalized)
	}
}

func TestDecodeConfigStrict(t *testing.T) {
	type cfg struct {
		Name  string `json:"name"`
		Count int    `json:"count"`
	}

	var c cfg
	if err := tools.DecodeConfig(nil, &c); err != nil {
		t.Fatalf("DecodeConfig(nil): %v", err)
	}
	if c.Name != "" || c.Count != 0 {
		t.Fatalf("empty config decoded non-zero: %+v", c)
	}

	c = cfg{}
	if err := tools.DecodeConfig(json.RawMessage(` { "name": "a", "count": 2 } `), &c); err != nil {
		t.Fatalf("DecodeConfig object: %v", err)
	}
	if c.Name != "a" || c.Count != 2 {
		t.Fatalf("decoded = %+v", c)
	}

	cases := []struct {
		name string
		raw  string
	}{
		{"unknown field", `{"name":"a","extra":1}`},
		{"trailing object", `{"name":"a"}{"count":2}`},
		{"trailing garbage", `{"name":"a"} garbage`},
		{"null", `null`},
		{"array", `[]`},
		{"string", `"x"`},
		{"invalid", `{"name":`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var dst cfg
			if err := tools.DecodeConfig(json.RawMessage(tc.raw), &dst); err == nil {
				t.Fatalf("DecodeConfig(%s) should fail", tc.raw)
			}
		})
	}
}

func TestRegistryConcurrentAccess(t *testing.T) {
	r := tools.NewRegistry()
	if err := r.Register(echoPlugin{}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				_, _ = r.Get("echo")
				_ = r.List()
				_, _ = r.ValidateConfig("echo", json.RawMessage(`{"prefix":"p"}`))
				tool, err := r.Build(tools.AgentSpec{Name: "n", ToolType: "echo", ToolConfig: json.RawMessage(`{"prefix":"p"}`)})
				if err != nil {
					t.Errorf("Build: %v", err)
					return
				}
				if _, err := tool.Invoke(context.Background(), tools.Invocation{Capability: "echo", Arguments: json.RawMessage(`{"text":"x"}`)}); err != nil {
					t.Errorf("Invoke: %v", err)
					return
				}
			}
		}()
	}
	wg.Wait()
}
