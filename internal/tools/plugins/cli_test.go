package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentplatform/internal/tools"
)

func writeCLIScript(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tool.sh")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatalf("write script: %v", err)
	}
	return path
}

func buildCLITool(t *testing.T, cfg any) tools.Tool {
	t.Helper()
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal cli config: %v", err)
	}
	plugin := NewCLIPlugin()
	normalized, err := plugin.ValidateConfig(raw)
	if err != nil {
		t.Fatalf("validate cli config: %v", err)
	}
	spec := tools.AgentSpec{
		AgentID:          "agent-cli",
		Name:             "CLI 编码助手",
		Role:             "外部 CLI 工具",
		Responsibilities: "给出代码建议",
		SystemPrompt:     "你是编程助手。",
		ToolType:         ToolTypeCLI,
		ToolConfig:       normalized,
	}
	tool, err := plugin.Build(spec)
	if err != nil {
		t.Fatalf("build cli tool: %v", err)
	}
	return tool
}

func TestCLIPluginDescriptorAndValidateConfig(t *testing.T) {
	p := NewCLIPlugin()
	d := p.Descriptor()
	if d.Type != "cli" || d.Label != "CLI 子进程" || !d.Builtin {
		t.Fatalf("descriptor mismatch: %+v", d)
	}
	if len(d.Capabilities) != 1 || d.Capabilities[0].Name != "consult" {
		t.Fatalf("cli capabilities = %+v", d.Capabilities)
	}

	fields := map[string]tools.ConfigField{}
	for _, f := range d.ConfigFields {
		fields[f.Key] = f
	}
	for _, key := range []string{"command", "args", "promptMode", "workdir", "timeoutSeconds", "env"} {
		if _, ok := fields[key]; !ok {
			t.Errorf("cli configFields missing %q", key)
		}
	}
	if !fields["command"].Required || fields["command"].Kind != tools.ConfigFieldKindString {
		t.Errorf("command field = %+v", fields["command"])
	}
	if fields["args"].Kind != tools.ConfigFieldKindJSON {
		t.Errorf("args kind = %q, want json", fields["args"].Kind)
	}
	if fields["promptMode"].Kind != tools.ConfigFieldKindSelect || fields["promptMode"].Default != "stdin" {
		t.Errorf("promptMode field = %+v", fields["promptMode"])
	}
	if fields["timeoutSeconds"].Kind != tools.ConfigFieldKindNumber || fields["timeoutSeconds"].Default != 120 {
		t.Errorf("timeoutSeconds field = %+v", fields["timeoutSeconds"])
	}
	if fields["env"].Kind != tools.ConfigFieldKindJSON {
		t.Errorf("env kind = %q, want json", fields["env"].Kind)
	}

	if len(d.Presets) != 2 {
		t.Fatalf("presets len = %d, want 2", len(d.Presets))
	}
	presets := map[string]map[string]any{}
	for _, preset := range d.Presets {
		var cfg map[string]any
		if err := json.Unmarshal(preset.Config, &cfg); err != nil {
			t.Fatalf("preset %q config should be JSON object: %v (%s)", preset.Name, err, preset.Config)
		}
		presets[preset.Name] = cfg
	}
	codex := presets["Codex CLI"]
	if codex == nil {
		t.Fatalf("missing Codex CLI preset: %+v", d.Presets)
	}
	if codex["command"] != "codex" || codex["promptMode"] != "stdin" || codex["timeoutSeconds"] != float64(120) {
		t.Errorf("Codex CLI preset = %+v", codex)
	}
	if args, ok := codex["args"].([]any); !ok || len(args) != 2 || args[0] != "exec" || args[1] != "--skip-git-repo-check" {
		t.Errorf("Codex CLI args = %+v", codex["args"])
	}
	trae := presets["Trae CLI"]
	if trae == nil {
		t.Fatalf("missing Trae CLI preset: %+v", d.Presets)
	}
	if trae["command"] != "trae" || trae["promptMode"] != "stdin" || trae["timeoutSeconds"] != float64(120) {
		t.Errorf("Trae CLI preset = %+v", trae)
	}
	if args, ok := trae["args"].([]any); !ok || len(args) != 0 {
		t.Errorf("Trae CLI args = %+v", trae["args"])
	}

	// 最小配置规范化默认值。
	norm, err := p.ValidateConfig(json.RawMessage(`{"command":" codex "}`))
	if err != nil {
		t.Fatalf("ValidateConfig minimal: %v", err)
	}
	var minimal map[string]any
	if err := json.Unmarshal(norm, &minimal); err != nil {
		t.Fatalf("decode normalized config: %v", err)
	}
	if minimal["command"] != "codex" || minimal["promptMode"] != "stdin" || minimal["timeoutSeconds"] != float64(120) {
		t.Errorf("normalized minimal config = %s", norm)
	}
	if args, ok := minimal["args"].([]any); !ok || len(args) != 0 {
		t.Errorf("normalized args should be []: %s", norm)
	}
	if _, ok := minimal["workdir"]; ok {
		t.Errorf("empty workdir should be omitted: %s", norm)
	}
	if _, ok := minimal["env"]; ok {
		t.Errorf("empty env should be omitted: %s", norm)
	}

	// 完整配置（arg 模式）。
	fullRaw := `{"command":"codex","args":["--ask","{{prompt}}"],"promptMode":"arg","workdir":" /tmp ","timeoutSeconds":30,"env":{"KEY":"V"}}`
	fullNorm, err := p.ValidateConfig(json.RawMessage(fullRaw))
	if err != nil {
		t.Fatalf("ValidateConfig full: %v", err)
	}
	var full map[string]any
	if err := json.Unmarshal(fullNorm, &full); err != nil {
		t.Fatalf("decode full normalized config: %v", err)
	}
	if full["promptMode"] != "arg" || full["workdir"] != "/tmp" || full["timeoutSeconds"] != float64(30) {
		t.Errorf("normalized full config = %s", fullNorm)
	}
	env, ok := full["env"].(map[string]any)
	if !ok || env["KEY"] != "V" {
		t.Errorf("normalized env = %+v", full["env"])
	}

	invalid := []struct {
		name string
		raw  string
	}{
		{"empty", ``},
		{"empty object", `{}`},
		{"blank command", `{"command":"   "}`},
		{"unknown field", `{"command":"codex","extra":1}`},
		{"invalid promptMode", `{"command":"codex","promptMode":"shell"}`},
		{"arg missing placeholder", `{"command":"codex","promptMode":"arg","args":["--ask"]}`},
		{"timeout zero", `{"command":"codex","timeoutSeconds":0}`},
		{"timeout negative", `{"command":"codex","timeoutSeconds":-1}`},
		{"timeout too large", `{"command":"codex","timeoutSeconds":601}`},
		{"timeout float", `{"command":"codex","timeoutSeconds":1.5}`},
		{"env non-string", `{"command":"codex","env":{"A":1}}`},
		{"env blank key", `{"command":"codex","env":{" ":"v"}}`},
		{"args non-string", `{"command":"codex","args":[1]}`},
		{"args non-array", `{"command":"codex","args":"exec"}`},
		{"null", `null`},
		{"trailing content", `{"command":"codex"} {}`},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := p.ValidateConfig(json.RawMessage(tc.raw)); err == nil {
				t.Fatalf("ValidateConfig(%s) should fail", tc.raw)
			}
		})
	}

	// Build 也会校验配置。
	if _, err := p.Build(tools.AgentSpec{ToolConfig: json.RawMessage(`{"command":"codex","promptMode":"arg"}`)}); err == nil {
		t.Fatal("Build with invalid config should fail")
	}
}

func TestCLIInvokeStdin(t *testing.T) {
	script := writeCLIScript(t, "cat\n")
	tool := buildCLITool(t, map[string]any{"command": script})
	res, err := tool.Invoke(context.Background(), tools.Invocation{
		Capability: "consult",
		Arguments:  json.RawMessage(`{"question":"如何降低发布风险？"}`),
		Agent:      tools.AgentSpec{Name: "CLI 编码助手", Role: "外部 CLI 工具"},
		Context:    testConsultContext(),
	})
	if err != nil {
		t.Fatalf("Invoke stdin: %v", err)
	}
	for _, want := range []string{"如何降低发布风险？", "Q1 版本上线计划", "CLI 编码助手", "给出反例与缓释建议", "排期依赖第三方团队"} {
		if !strings.Contains(res.Text, want) {
			t.Errorf("stdin result should contain %q: %s", want, res.Text)
		}
	}
}

func TestCLIInvokeArg(t *testing.T) {
	script := writeCLIScript(t, "printf '%s' \"$2\"\n")
	tool := buildCLITool(t, map[string]any{
		"command":    script,
		"args":       []string{"--ask", "{{prompt}}"},
		"promptMode": "arg",
	})
	res, err := tool.Invoke(context.Background(), tools.Invocation{
		Capability: "consult",
		Arguments:  json.RawMessage(`{"question":"arg 模式问题？"}`),
		Agent:      tools.AgentSpec{Name: "CLI 编码助手", Role: "外部 CLI 工具"},
		Context:    testConsultContext(),
	})
	if err != nil {
		t.Fatalf("Invoke arg: %v", err)
	}
	if !strings.Contains(res.Text, "arg 模式问题？") || !strings.Contains(res.Text, "Q1 版本上线计划") {
		t.Errorf("arg result missing prompt content: %s", res.Text)
	}
	if strings.Contains(res.Text, "{{prompt}}") {
		t.Errorf("arg placeholder should be replaced: %s", res.Text)
	}
	if strings.HasPrefix(res.Text, "--ask") {
		t.Errorf("arg result should be prompt only (from $2): %s", res.Text)
	}
}

func TestCLIInvokeEnvAndTempWorkdir(t *testing.T) {
	script := writeCLIScript(t, `printf '%s|%s|%s|%s' "$TOOL_TEST_ENV" "$TOOL_TEST_OVERRIDE" "$TOOL_TEST_INHERIT" "$(pwd)"`+"\n")
	t.Setenv("TOOL_TEST_INHERIT", "from-base")
	t.Setenv("TOOL_TEST_OVERRIDE", "base-value")
	tool := buildCLITool(t, map[string]any{
		"command": script,
		"env": map[string]string{
			"TOOL_TEST_ENV":      "from-config",
			"TOOL_TEST_OVERRIDE": "config-value",
		},
	})
	res, err := tool.Invoke(context.Background(), tools.Invocation{
		Capability: "consult",
		Arguments:  json.RawMessage(`{"question":"env 测试"}`),
	})
	if err != nil {
		t.Fatalf("Invoke env: %v", err)
	}
	parts := strings.Split(res.Text, "|")
	if len(parts) != 4 {
		t.Fatalf("unexpected env output %q", res.Text)
	}
	if parts[0] != "from-config" {
		t.Errorf("TOOL_TEST_ENV = %q, want from-config", parts[0])
	}
	if parts[1] != "config-value" {
		t.Errorf("TOOL_TEST_OVERRIDE = %q, want config-value (config should override base env)", parts[1])
	}
	if parts[2] != "from-base" {
		t.Errorf("TOOL_TEST_INHERIT = %q, want from-base", parts[2])
	}
	workdir := parts[3]
	if !strings.Contains(workdir, "agentplatform-tool-") {
		t.Errorf("temporary workdir = %q, want prefix agentplatform-tool-", workdir)
	}
	if _, err := os.Stat(workdir); !os.IsNotExist(err) {
		t.Errorf("temporary workdir %q should be removed after Invoke (err=%v)", workdir, err)
	}
}

func TestCLIInvokeExplicitWorkdir(t *testing.T) {
	script := writeCLIScript(t, "pwd\n")
	workdir := t.TempDir()
	tool := buildCLITool(t, map[string]any{"command": script, "workdir": workdir})
	res, err := tool.Invoke(context.Background(), tools.Invocation{
		Capability: "consult",
		Arguments:  json.RawMessage(`{"question":"workdir 测试"}`),
	})
	if err != nil {
		t.Fatalf("Invoke workdir: %v", err)
	}
	gotResolved, err := filepath.EvalSymlinks(res.Text)
	if err != nil {
		t.Fatalf("eval result workdir: %v", err)
	}
	wantResolved, err := filepath.EvalSymlinks(workdir)
	if err != nil {
		t.Fatalf("eval expected workdir: %v", err)
	}
	if gotResolved != wantResolved {
		t.Errorf("workdir = %q, want %q", gotResolved, wantResolved)
	}
	if _, err := os.Stat(workdir); err != nil {
		t.Errorf("explicit workdir should not be removed: %v", err)
	}
}

func TestCLIInvokeNonZeroExitIncludesStderr(t *testing.T) {
	script := writeCLIScript(t, "echo \"fatal boom happened\" >&2\nexit 3\n")
	tool := buildCLITool(t, map[string]any{"command": script})
	_, err := tool.Invoke(context.Background(), tools.Invocation{
		Capability: "consult",
		Arguments:  json.RawMessage(`{"question":"失败测试"}`),
	})
	if err == nil {
		t.Fatal("Invoke should fail on non-zero exit")
	}
	if !strings.Contains(err.Error(), "3") || !strings.Contains(err.Error(), "fatal boom happened") {
		t.Fatalf("error should include exit code and stderr summary: %v", err)
	}
}

func TestCLIInvokeEmptyOutput(t *testing.T) {
	script := writeCLIScript(t, "exit 0\n")
	tool := buildCLITool(t, map[string]any{"command": script})
	_, err := tool.Invoke(context.Background(), tools.Invocation{
		Capability: "consult",
		Arguments:  json.RawMessage(`{"question":"空输出"}`),
	})
	if err == nil || !strings.Contains(err.Error(), "没有输出") {
		t.Fatalf("empty output err = %v", err)
	}
}

func TestCLIInvokeStartError(t *testing.T) {
	tool := buildCLITool(t, map[string]any{"command": filepath.Join(t.TempDir(), "missing-command")})
	_, err := tool.Invoke(context.Background(), tools.Invocation{
		Capability: "consult",
		Arguments:  json.RawMessage(`{"question":"不存在命令"}`),
	})
	if err == nil || !strings.Contains(err.Error(), "启动命令") {
		t.Fatalf("start error = %v", err)
	}
}

func TestCLIInvokeInvalidInvocation(t *testing.T) {
	script := writeCLIScript(t, "cat\n")
	tool := buildCLITool(t, map[string]any{"command": script})
	cases := []struct {
		name string
		req  tools.Invocation
	}{
		{"unsupported capability", tools.Invocation{Capability: "other", Arguments: json.RawMessage(`{"question":"q"}`)}},
		{"missing question", tools.Invocation{Capability: "consult", Arguments: json.RawMessage(`{}`)}},
		{"invalid args", tools.Invocation{Capability: "consult", Arguments: json.RawMessage(`not-json`)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := tool.Invoke(context.Background(), tc.req); err == nil {
				t.Fatal("Invoke should fail")
			}
		})
	}
}

func TestCLIInvokeTimeoutKillsProcessGroup(t *testing.T) {
	script := writeCLIScript(t, "sleep 30 &\nwait\n")
	tool := buildCLITool(t, map[string]any{"command": script, "timeoutSeconds": 1})
	start := time.Now()
	_, err := tool.Invoke(context.Background(), tools.Invocation{
		Capability: "consult",
		Arguments:  json.RawMessage(`{"question":"超时测试"}`),
	})
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("Invoke should time out")
	}
	if !strings.Contains(err.Error(), "超时") || !strings.Contains(err.Error(), "1 秒") {
		t.Fatalf("timeout error = %v", err)
	}
	if elapsed > 4*time.Second {
		t.Fatalf("timeout took %v, want < 4s (process group should be killed)", elapsed)
	}
}

func TestCLIInvokeCancelKillsProcessGroup(t *testing.T) {
	script := writeCLIScript(t, "sleep 30 &\nwait\n")
	tool := buildCLITool(t, map[string]any{"command": script, "timeoutSeconds": 30})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		time.Sleep(150 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	_, err := tool.Invoke(ctx, tools.Invocation{
		Capability: "consult",
		Arguments:  json.RawMessage(`{"question":"取消测试"}`),
	})
	elapsed := time.Since(start)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if elapsed > 4*time.Second {
		t.Fatalf("cancel took %v, want < 4s (process group should be killed)", elapsed)
	}
}

func TestCLIInvokeTruncatesOutputAt64KB(t *testing.T) {
	script := writeCLIScript(t, "head -c 100000 /dev/zero | tr '\\0' 'a'\n")
	tool := buildCLITool(t, map[string]any{"command": script})
	res, err := tool.Invoke(context.Background(), tools.Invocation{
		Capability: "consult",
		Arguments:  json.RawMessage(`{"question":"截断测试"}`),
	})
	if err != nil {
		t.Fatalf("Invoke truncation: %v", err)
	}
	const marker = "...[输出已截断，仅保留前 64KB]"
	if !strings.HasSuffix(res.Text, marker) {
		t.Fatalf("truncated output should end with marker: %q", res.Text[len(res.Text)-min(len(res.Text), 80):])
	}
	prefix := strings.TrimSuffix(res.Text, "\n"+marker)
	if len(prefix) != 64*1024 {
		t.Errorf("truncated prefix len = %d, want %d", len(prefix), 64*1024)
	}
	if strings.Trim(prefix, "a") != "" {
		t.Errorf("truncated prefix should be all 'a' (first 64KB)")
	}
}
