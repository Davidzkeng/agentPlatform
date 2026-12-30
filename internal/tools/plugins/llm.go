package plugins

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"agentplatform/internal/llm"
	"agentplatform/internal/tools"
)

// LLMPlugin 是平台模型工具插件：使用平台 LLM 客户端回答 consult 咨询。
type LLMPlugin struct {
	client llm.Client
}

// NewLLMPlugin 构造平台模型插件。
func NewLLMPlugin(client llm.Client) *LLMPlugin {
	return &LLMPlugin{client: client}
}

var _ tools.Plugin = (*LLMPlugin)(nil)

// Descriptor 返回平台模型插件描述。
func (p *LLMPlugin) Descriptor() tools.Descriptor {
	return tools.Descriptor{
		Type:          ToolTypeLLM,
		Label:         "平台模型",
		Description:   "使用平台 LLM 作为工具，沿用 Agent 顶层的 model 与 temperature 配置；在会议中由 Agent 自主调用获取该角色的专业意见。",
		Builtin:       true,
		ConfigFields:  []tools.ConfigField{},
		DefaultConfig: json.RawMessage("{}"),
		Presets:       []tools.Preset{},
		Capabilities:  consultCapabilities(),
	}
}

// ValidateConfig 仅接受空配置或 {}。
func (p *LLMPlugin) ValidateConfig(raw json.RawMessage) (json.RawMessage, error) {
	var cfg struct{}
	if err := tools.DecodeConfig(raw, &cfg); err != nil {
		return nil, fmt.Errorf("llm 工具不接受配置项（模型与温度请在 Agent 顶层设置）: %w", err)
	}
	return json.RawMessage("{}"), nil
}

// Build 按 Agent 快照构建平台模型工具。
func (p *LLMPlugin) Build(spec tools.AgentSpec) (tools.Tool, error) {
	if p.client == nil {
		return nil, fmt.Errorf("llm 插件未配置 LLM 客户端")
	}
	return &llmTool{client: p.client, spec: spec}, nil
}

type llmTool struct {
	client llm.Client
	spec   tools.AgentSpec
}

func (t *llmTool) Capabilities() []tools.Capability {
	return consultCapabilities()
}

func (t *llmTool) Invoke(ctx context.Context, req tools.Invocation) (tools.Result, error) {
	if strings.TrimSpace(req.Capability) != consultCapabilityName {
		return tools.Result{}, fmt.Errorf("llm 工具不支持能力 %q", req.Capability)
	}
	question, err := parseConsultArguments(req.Arguments)
	if err != nil {
		return tools.Result{}, fmt.Errorf("llm 工具调用失败: %w", err)
	}
	spec := effectiveAgentSpec(t.spec, req.Agent)
	system := buildConsultSystemPrompt(spec, consultToolInstruction())
	user := buildConsultUserPrompt(req.Context, question)

	out, err := t.client.Chat(ctx, llm.ChatRequest{
		Model:       strings.TrimSpace(spec.Model),
		Messages:    []llm.Message{{Role: "system", Content: system}, {Role: "user", Content: user}},
		Temperature: spec.Temperature,
		Kind:        llm.KindTool,
		Hints: llm.RequestHints{
			Topic:     req.Context.Topic,
			PhaseKey:  req.Context.PhaseKey,
			PhaseName: req.Context.PhaseName,
			AgentName: spec.Name,
			AgentRole: spec.Role,
		},
	})
	if err != nil {
		return tools.Result{}, fmt.Errorf("llm 工具调用失败: %w", err)
	}
	text := strings.TrimSpace(out)
	if text == "" {
		return tools.Result{}, fmt.Errorf("llm 工具返回为空")
	}
	return tools.Result{Text: text}, nil
}
