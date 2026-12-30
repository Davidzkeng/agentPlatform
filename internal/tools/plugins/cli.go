package plugins

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
	"syscall"
	"time"

	"agentplatform/internal/tools"
)

const (
	cliDefaultTimeoutSeconds = 120
	cliMinTimeoutSeconds     = 1
	cliMaxTimeoutSeconds     = 600
	cliMaxOutputBytes        = 64 * 1024
	cliMaxStderrBytes        = 8 * 1024
	cliPromptPlaceholder     = "{{prompt}}"

	cliPromptModeStdin = "stdin"
	cliPromptModeArg   = "arg"
)

type cliRawConfig struct {
	Command        string            `json:"command"`
	Args           []string          `json:"args"`
	PromptMode     string            `json:"promptMode"`
	Workdir        string            `json:"workdir"`
	TimeoutSeconds *int              `json:"timeoutSeconds"`
	Env            map[string]string `json:"env"`
}

type cliConfig struct {
	Command        string            `json:"command"`
	Args           []string          `json:"args"`
	PromptMode     string            `json:"promptMode"`
	Workdir        string            `json:"workdir,omitempty"`
	TimeoutSeconds int               `json:"timeoutSeconds"`
	Env            map[string]string `json:"env,omitempty"`
}

// CLIPlugin 是本机 CLI 子进程工具插件。
type CLIPlugin struct{}

// NewCLIPlugin 构造 CLI 子进程插件。
func NewCLIPlugin() *CLIPlugin {
	return &CLIPlugin{}
}

var _ tools.Plugin = (*CLIPlugin)(nil)

// Descriptor 返回 CLI 子进程插件描述与 Codex/Trae 预设。
func (p *CLIPlugin) Descriptor() tools.Descriptor {
	codexConfig := mustRawJSON(cliConfig{
		Command:        "codex",
		Args:           []string{"exec", "--skip-git-repo-check"},
		PromptMode:     cliPromptModeStdin,
		TimeoutSeconds: cliDefaultTimeoutSeconds,
	})
	traeConfig := mustRawJSON(cliConfig{
		Command:        "trae",
		Args:           []string{},
		PromptMode:     cliPromptModeStdin,
		TimeoutSeconds: cliDefaultTimeoutSeconds,
	})
	return tools.Descriptor{
		Type:        ToolTypeCLI,
		Label:       "CLI 子进程",
		Description: "在服务端直接执行本机 CLI 命令（不经过 shell），把 Agent 身份与会议上下文作为提示交给命令行工具；适合接入 Codex CLI、Trae CLI 等本地智能体。",
		Builtin:     true,
		ConfigFields: []tools.ConfigField{
			{
				Key:         "command",
				Label:       "命令",
				Kind:        tools.ConfigFieldKindString,
				Required:    true,
				Placeholder: "codex",
				Help:        "要执行的命令名或可执行文件绝对路径（直接 exec，不经过 shell）",
			},
			{
				Key:         "args",
				Label:       "参数",
				Kind:        tools.ConfigFieldKindJSON,
				Placeholder: `["exec","--skip-git-repo-check"]`,
				Help:        "JSON 字符串数组；arg 模式必须包含 {{prompt}} 占位符",
			},
			{
				Key:      "promptMode",
				Label:    "提示传入方式",
				Kind:     tools.ConfigFieldKindSelect,
				Default:  cliPromptModeStdin,
				Options:  []string{cliPromptModeStdin, cliPromptModeArg},
				Help:     "stdin：通过标准输入传入完整提示；arg：将 {{prompt}} 替换为提示后作为参数传入",
				Required: false,
			},
			{
				Key:         "workdir",
				Label:       "工作目录",
				Kind:        tools.ConfigFieldKindString,
				Placeholder: "留空则使用临时目录",
				Help:        "留空时每次调用创建临时目录并在结束后清理",
			},
			{
				Key:     "timeoutSeconds",
				Label:   "超时（秒）",
				Kind:    tools.ConfigFieldKindNumber,
				Default: cliDefaultTimeoutSeconds,
				Help:    "允许范围 1-600 秒，超时会终止整个进程组",
			},
			{
				Key:         "env",
				Label:       "环境变量",
				Kind:        tools.ConfigFieldKindJSON,
				Placeholder: `{"KEY":"VALUE"}`,
				Help:        "JSON 对象；在服务端环境变量基础上合并，仅作用于工具子进程",
			},
		},
		DefaultConfig: mustRawJSON(map[string]any{
			"args":           []string{},
			"promptMode":     cliPromptModeStdin,
			"timeoutSeconds": cliDefaultTimeoutSeconds,
		}),
		Presets: []tools.Preset{
			{
				Name:        "Codex CLI",
				Description: "OpenAI Codex 命令行智能体（按实际安装版本调整参数）",
				Config:      codexConfig,
			},
			{
				Name:        "Trae CLI",
				Description: "Trae 命令行智能体（按实际安装版本调整命令与参数）",
				Config:      traeConfig,
			},
		},
		Capabilities: consultCapabilities(),
	}
}

func parseCLIConfig(raw json.RawMessage) (cliConfig, error) {
	var rawCfg cliRawConfig
	if err := tools.DecodeConfig(raw, &rawCfg); err != nil {
		return cliConfig{}, fmt.Errorf("cli 配置格式错误: %w", err)
	}
	command := strings.TrimSpace(rawCfg.Command)
	if command == "" {
		return cliConfig{}, errors.New("command 不能为空")
	}
	mode := strings.ToLower(strings.TrimSpace(rawCfg.PromptMode))
	if mode == "" {
		mode = cliPromptModeStdin
	}
	if mode != cliPromptModeStdin && mode != cliPromptModeArg {
		return cliConfig{}, fmt.Errorf("promptMode 仅支持 stdin 或 arg，当前为 %q", rawCfg.PromptMode)
	}
	args := make([]string, len(rawCfg.Args))
	copy(args, rawCfg.Args)
	if mode == cliPromptModeArg {
		hasPlaceholder := false
		for _, arg := range args {
			if strings.Contains(arg, cliPromptPlaceholder) {
				hasPlaceholder = true
				break
			}
		}
		if !hasPlaceholder {
			return cliConfig{}, fmt.Errorf("arg 模式下 args 必须包含 %s 占位符", cliPromptPlaceholder)
		}
	}
	timeout := cliDefaultTimeoutSeconds
	if rawCfg.TimeoutSeconds != nil {
		timeout = *rawCfg.TimeoutSeconds
	}
	if timeout < cliMinTimeoutSeconds || timeout > cliMaxTimeoutSeconds {
		return cliConfig{}, fmt.Errorf("timeoutSeconds 必须在 %d 到 %d 之间，当前为 %d", cliMinTimeoutSeconds, cliMaxTimeoutSeconds, timeout)
	}
	var env map[string]string
	if len(rawCfg.Env) > 0 {
		env = make(map[string]string, len(rawCfg.Env))
		for key, value := range rawCfg.Env {
			trimmedKey := strings.TrimSpace(key)
			if trimmedKey == "" {
				return cliConfig{}, errors.New("env 变量名不能为空")
			}
			env[trimmedKey] = value
		}
	}
	return cliConfig{
		Command:        command,
		Args:           args,
		PromptMode:     mode,
		Workdir:        strings.TrimSpace(rawCfg.Workdir),
		TimeoutSeconds: timeout,
		Env:            env,
	}, nil
}

// ValidateConfig 严格校验并规范化 cli 工具配置。
func (p *CLIPlugin) ValidateConfig(raw json.RawMessage) (json.RawMessage, error) {
	cfg, err := parseCLIConfig(raw)
	if err != nil {
		return nil, err
	}
	return tools.MarshalConfig(cfg)
}

// Build 按 Agent 快照构建 CLI 工具实例。
func (p *CLIPlugin) Build(spec tools.AgentSpec) (tools.Tool, error) {
	cfg, err := parseCLIConfig(spec.ToolConfig)
	if err != nil {
		return nil, err
	}
	return &cliTool{cfg: cfg, spec: spec}, nil
}

type cliTool struct {
	cfg  cliConfig
	spec tools.AgentSpec
}

func (t *cliTool) Capabilities() []tools.Capability {
	return consultCapabilities()
}

func (t *cliTool) Invoke(ctx context.Context, req tools.Invocation) (tools.Result, error) {
	if strings.TrimSpace(req.Capability) != consultCapabilityName {
		return tools.Result{}, fmt.Errorf("cli 工具不支持能力 %q", req.Capability)
	}
	question, err := parseConsultArguments(req.Arguments)
	if err != nil {
		return tools.Result{}, fmt.Errorf("cli 工具调用失败: %w", err)
	}
	spec := effectiveAgentSpec(t.spec, req.Agent)
	prompt := buildConsultPrompt(spec, req.Context, question, consultToolInstruction())

	workdir := t.cfg.Workdir
	var tempDir string
	if workdir == "" {
		tempDir, err = os.MkdirTemp("", "agentplatform-tool-*")
		if err != nil {
			return tools.Result{}, fmt.Errorf("cli 工具创建临时工作目录失败: %w", err)
		}
		workdir = tempDir
	}
	defer func() {
		if tempDir != "" {
			_ = os.RemoveAll(tempDir)
		}
	}()

	runCtx, cancel := context.WithTimeout(ctx, time.Duration(t.cfg.TimeoutSeconds)*time.Second)
	defer cancel()

	args := make([]string, len(t.cfg.Args))
	for i, arg := range t.cfg.Args {
		if t.cfg.PromptMode == cliPromptModeArg {
			args[i] = strings.ReplaceAll(arg, cliPromptPlaceholder, prompt)
		} else {
			args[i] = arg
		}
	}

	cmd := exec.CommandContext(runCtx, t.cfg.Command, args...)
	cmd.Dir = workdir
	cmd.Env = mergedEnv(os.Environ(), t.cfg.Env)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdout := &limitedBuffer{limit: cliMaxOutputBytes}
	stderr := &limitedBuffer{limit: cliMaxStderrBytes}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if t.cfg.PromptMode == cliPromptModeStdin {
		cmd.Stdin = strings.NewReader(prompt)
	}

	if err := cmd.Start(); err != nil {
		return tools.Result{}, fmt.Errorf("cli 工具启动命令 %q 失败: %w", t.cfg.Command, err)
	}
	pid := cmd.Process.Pid
	waitCh := make(chan error, 1)
	go func() {
		waitCh <- cmd.Wait()
	}()
	var waitErr error
	select {
	case waitErr = <-waitCh:
	case <-runCtx.Done():
		// 仅在进程启动后、仍在运行时杀整个进程组，避免遗留子进程。
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		waitErr = <-waitCh
	}

	if parentErr := ctx.Err(); parentErr != nil {
		return tools.Result{}, fmt.Errorf("cli 工具调用已取消: %w", parentErr)
	}
	if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		msg := fmt.Sprintf("cli 工具执行超时（%d 秒）", t.cfg.TimeoutSeconds)
		if summary := stderrSummary(stderr.String()); summary != "" {
			msg += "：" + summary
		}
		return tools.Result{}, errors.New(msg)
	}
	if waitErr != nil {
		summary := stderrSummary(stderr.String())
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			if summary != "" {
				return tools.Result{}, fmt.Errorf("cli 工具执行失败（退出码 %d）：%s", exitErr.ExitCode(), summary)
			}
			return tools.Result{}, fmt.Errorf("cli 工具执行失败（退出码 %d）", exitErr.ExitCode())
		}
		if summary != "" {
			return tools.Result{}, fmt.Errorf("cli 工具执行失败：%v：%s", waitErr, summary)
		}
		return tools.Result{}, fmt.Errorf("cli 工具执行失败: %w", waitErr)
	}

	text := strings.TrimSpace(stdout.String())
	if text == "" {
		if summary := stderrSummary(stderr.String()); summary != "" {
			return tools.Result{}, fmt.Errorf("cli 工具没有输出内容（stderr：%s）", summary)
		}
		return tools.Result{}, errors.New("cli 工具没有输出内容")
	}
	if stdout.truncated {
		text += "\n...[输出已截断，仅保留前 64KB]"
	}
	return tools.Result{Text: text}, nil
}

type limitedBuffer struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if b.buf.Len() < b.limit {
		remain := b.limit - b.buf.Len()
		if len(p) > remain {
			_, _ = b.buf.Write(p[:remain])
			b.truncated = true
		} else {
			_, _ = b.buf.Write(p)
		}
	} else {
		b.truncated = true
	}
	// 始终返回完整写入字节数，避免子进程因管道错误中断。
	return len(p), nil
}

func (b *limitedBuffer) String() string {
	return b.buf.String()
}

func mergedEnv(base []string, extra map[string]string) []string {
	if len(extra) == 0 {
		return base
	}
	env := make([]string, 0, len(base)+len(extra))
	for _, kv := range base {
		key, _, _ := strings.Cut(kv, "=")
		if _, overridden := extra[key]; overridden {
			continue
		}
		env = append(env, kv)
	}
	keys := make([]string, 0, len(extra))
	for key := range extra {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		env = append(env, key+"="+extra[key])
	}
	return env
}

func stderrSummary(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	trimmed = strings.Join(strings.Fields(trimmed), " ")
	return truncateRunes(trimmed, 500)
}
