package plugins

import (
	"testing"

	"agentplatform/internal/llm"
	"agentplatform/internal/tools"
)

func TestRegisterAll(t *testing.T) {
	r := tools.NewRegistry()
	if err := RegisterAll(nil, llm.NewMockClient()); err == nil {
		t.Fatal("RegisterAll(nil registry) should fail")
	}
	if err := RegisterAll(r, llm.NewMockClient()); err != nil {
		t.Fatalf("RegisterAll: %v", err)
	}
	list := r.List()
	want := []string{"cli", "http", "llm", "remote"}
	if len(list) != len(want) {
		t.Fatalf("registered plugin count = %d, want %d", len(list), len(want))
	}
	for i, d := range list {
		if d.Type != want[i] {
			t.Errorf("list[%d].type = %q, want %q", i, d.Type, want[i])
		}
		if !d.Builtin {
			t.Errorf("plugin %s should be builtin", d.Type)
		}
	}
	// 重复注册失败。
	if err := RegisterAll(r, llm.NewMockClient()); err == nil {
		t.Fatal("second RegisterAll should fail on duplicate types")
	}
	// 每个内置插件都能按默认/合法配置构建。
	if _, err := r.Build(tools.AgentSpec{ToolType: "llm"}); err != nil {
		t.Errorf("build llm: %v", err)
	}
	if _, err := r.Build(tools.AgentSpec{ToolType: "cli", ToolConfig: []byte(`{"command":"codex"}`)}); err != nil {
		t.Errorf("build cli: %v", err)
	}
	if _, err := r.Build(tools.AgentSpec{ToolType: "http", ToolConfig: []byte(`{"baseUrl":"http://127.0.0.1:8080/v1","model":"m"}`)}); err != nil {
		t.Errorf("build http: %v", err)
	}
	if _, err := r.Build(tools.AgentSpec{ToolType: "remote", ToolConfig: []byte(`{"baseUrl":"http://127.0.0.1:8080","capabilities":[{"name":"get_status","inputSchema":{}}]}`)}); err != nil {
		t.Errorf("build remote: %v", err)
	}
}
