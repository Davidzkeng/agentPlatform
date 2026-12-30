package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"agentplatform/internal/llm"
	"agentplatform/internal/tools"
)

const (
	httpDefaultAPIKeyEnv      = "LLM_API_KEY"
	httpDefaultTimeoutSeconds = 120
	httpMinTimeoutSeconds     = 1
	httpMaxTimeoutSeconds     = 600
	httpMinTemperature        = 0.0
	httpMaxTemperature        = 2.0
)

type httpRawConfig struct {
	BaseURL        string   `json:"baseUrl"`
	Model          string   `json:"model"`
	APIKeyEnv      string   `json:"apiKeyEnv"`
	TimeoutSeconds *int     `json:"timeoutSeconds"`
	Temperature    *float64 `json:"temperature"`
}

type httpConfig struct {
	BaseURL        string   `json:"baseUrl"`
	Model          string   `json:"model"`
	APIKeyEnv      string   `json:"apiKeyEnv"`
	TimeoutSeconds int      `json:"timeoutSeconds"`
	Temperature    *float64 `json:"temperature,omitempty"`
}

// HTTPPlugin 是 OpenAI 兼容 HTTP 模型服务工具插件。
type HTTPPlugin struct{}

// NewHTTPPlugin 构造 HTTP 模型服务插件。
func NewHTTPPlugin() *HTTPPlugin {
	return &HTTPPlugin{}
}

var _ tools.Plugin = (*HTTPPlugin)(nil)

// Descriptor 返回 HTTP 模型服务插件描述。
func (p *HTTPPlugin) Descriptor() tools.Descriptor {
	return tools.Descriptor{
		Type:        ToolTypeHTTP,
		Label:       "HTTP 模型服务",
		Description: "通过 OpenAI 兼容的 HTTP 接口调用外部模型服务作为工具；仅保存 API Key 的环境变量名，不存储明文密钥。",
		Builtin:     true,
		ConfigFields: []tools.ConfigField{
			{
				Key:         "baseUrl",
				Label:       "Base URL",
				Kind:        tools.ConfigFieldKindString,
				Required:    true,
				Placeholder: "https://api.openai.com/v1",
				Help:        "OpenAI 兼容接口根地址（http/https），请求发往 {baseUrl}/chat/completions",
			},
			{
				Key:         "model",
				Label:       "模型",
				Kind:        tools.ConfigFieldKindString,
				Required:    true,
				Placeholder: "gpt-4o-mini",
				Help:        "调用模型服务时使用的模型名",
			},
			{
				Key:         "apiKeyEnv",
				Label:       "API Key 环境变量",
				Kind:        tools.ConfigFieldKindString,
				Default:     httpDefaultAPIKeyEnv,
				Placeholder: httpDefaultAPIKeyEnv,
				Help:        "保存环境变量名而非明文密钥；默认 LLM_API_KEY",
			},
			{
				Key:     "timeoutSeconds",
				Label:   "超时（秒）",
				Kind:    tools.ConfigFieldKindNumber,
				Default: httpDefaultTimeoutSeconds,
				Help:    "允许范围 1-600 秒",
			},
			{
				Key:         "temperature",
				Label:       "温度",
				Kind:        tools.ConfigFieldKindNumber,
				Placeholder: "0.7",
				Help:        "可选，范围 0-2；留空时沿用 Agent 顶层 temperature",
			},
		},
		DefaultConfig: mustRawJSON(map[string]any{
			"apiKeyEnv":      httpDefaultAPIKeyEnv,
			"timeoutSeconds": httpDefaultTimeoutSeconds,
		}),
		Presets:      []tools.Preset{},
		Capabilities: consultCapabilities(),
	}
}

func parseHTTPConfig(raw json.RawMessage) (httpConfig, error) {
	var rawCfg httpRawConfig
	if err := tools.DecodeConfig(raw, &rawCfg); err != nil {
		return httpConfig{}, fmt.Errorf("http 配置格式错误: %w", err)
	}
	baseURL, err := validateHTTPBaseURL(rawCfg.BaseURL)
	if err != nil {
		return httpConfig{}, err
	}
	model := strings.TrimSpace(rawCfg.Model)
	if model == "" {
		return httpConfig{}, errors.New("model 不能为空")
	}
	apiKeyEnv := strings.TrimSpace(rawCfg.APIKeyEnv)
	if apiKeyEnv == "" {
		apiKeyEnv = httpDefaultAPIKeyEnv
	}
	timeout := httpDefaultTimeoutSeconds
	if rawCfg.TimeoutSeconds != nil {
		timeout = *rawCfg.TimeoutSeconds
	}
	if timeout < httpMinTimeoutSeconds || timeout > httpMaxTimeoutSeconds {
		return httpConfig{}, fmt.Errorf("timeoutSeconds 必须在 %d 到 %d 之间，当前为 %d", httpMinTimeoutSeconds, httpMaxTimeoutSeconds, timeout)
	}
	if rawCfg.Temperature != nil {
		if *rawCfg.Temperature < httpMinTemperature || *rawCfg.Temperature > httpMaxTemperature {
			return httpConfig{}, fmt.Errorf("temperature 必须在 %.0f 到 %.0f 之间，当前为 %v", httpMinTemperature, httpMaxTemperature, *rawCfg.Temperature)
		}
	}
	return httpConfig{
		BaseURL:        baseURL,
		Model:          model,
		APIKeyEnv:      apiKeyEnv,
		TimeoutSeconds: timeout,
		Temperature:    rawCfg.Temperature,
	}, nil
}

// ValidateConfig 严格校验并规范化 http 工具配置。
func (p *HTTPPlugin) ValidateConfig(raw json.RawMessage) (json.RawMessage, error) {
	cfg, err := parseHTTPConfig(raw)
	if err != nil {
		return nil, err
	}
	return tools.MarshalConfig(cfg)
}

// Build 按 Agent 快照构建 HTTP 模型服务工具实例。
func (p *HTTPPlugin) Build(spec tools.AgentSpec) (tools.Tool, error) {
	cfg, err := parseHTTPConfig(spec.ToolConfig)
	if err != nil {
		return nil, err
	}
	return &httpTool{cfg: cfg, spec: spec}, nil
}

type httpTool struct {
	cfg  httpConfig
	spec tools.AgentSpec
}

func (t *httpTool) Capabilities() []tools.Capability {
	return consultCapabilities()
}

func (t *httpTool) Invoke(ctx context.Context, req tools.Invocation) (tools.Result, error) {
	if strings.TrimSpace(req.Capability) != consultCapabilityName {
		return tools.Result{}, fmt.Errorf("http 工具不支持能力 %q", req.Capability)
	}
	question, err := parseConsultArguments(req.Arguments)
	if err != nil {
		return tools.Result{}, fmt.Errorf("http 工具调用失败: %w", err)
	}
	apiKey := strings.TrimSpace(os.Getenv(t.cfg.APIKeyEnv))
	if apiKey == "" {
		return tools.Result{}, fmt.Errorf("http 工具缺少 API Key：环境变量 %s 未设置", t.cfg.APIKeyEnv)
	}
	spec := effectiveAgentSpec(t.spec, req.Agent)
	temperature := spec.Temperature
	if t.cfg.Temperature != nil {
		temperature = *t.cfg.Temperature
	}
	system := buildConsultSystemPrompt(spec, consultToolInstruction())
	user := buildConsultUserPrompt(req.Context, question)

	client := llm.NewOpenAIClient(t.cfg.BaseURL, apiKey, t.cfg.Model, time.Duration(t.cfg.TimeoutSeconds)*time.Second)
	out, err := client.Chat(ctx, llm.ChatRequest{
		Model:       t.cfg.Model,
		Messages:    []llm.Message{{Role: "system", Content: system}, {Role: "user", Content: user}},
		Temperature: temperature,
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
		return tools.Result{}, fmt.Errorf("http 工具调用模型服务失败: %w", err)
	}
	text := strings.TrimSpace(out)
	if text == "" {
		return tools.Result{}, errors.New("http 工具调用返回为空")
	}
	return tools.Result{Text: text}, nil
}
