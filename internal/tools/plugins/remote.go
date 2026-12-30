package plugins

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"agentplatform/internal/tools"
)

const (
	remoteDefaultInvokePath     = "/invoke"
	remoteDefaultTimeoutSeconds = 120
	remoteMinTimeoutSeconds     = 1
	remoteMaxTimeoutSeconds     = 600
	remoteMaxResponseBytes      = 1 << 20 // 1MB
	remoteMaxErrorSnippetBytes  = 512
)

var remoteCapabilityNamePattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

type remoteCapability struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

type remoteRawConfig struct {
	BaseURL        string             `json:"baseUrl"`
	InvokePath     string             `json:"invokePath"`
	APIKeyEnv      string             `json:"apiKeyEnv"`
	TimeoutSeconds *int               `json:"timeoutSeconds"`
	Capabilities   []remoteCapability `json:"capabilities"`
}

type remoteConfig struct {
	BaseURL        string             `json:"baseUrl"`
	InvokePath     string             `json:"invokePath"`
	APIKeyEnv      string             `json:"apiKeyEnv,omitempty"`
	TimeoutSeconds int                `json:"timeoutSeconds"`
	Capabilities   []remoteCapability `json:"capabilities"`
}

// RemotePlugin 是通用外部工具/机器人 HTTP 服务插件，能力由配置声明。
type RemotePlugin struct{}

// NewRemotePlugin 构造外部工具服务插件。
func NewRemotePlugin() *RemotePlugin {
	return &RemotePlugin{}
}

var _ tools.Plugin = (*RemotePlugin)(nil)

// Descriptor 返回外部工具服务插件描述（能力为空，由 capabilities 配置声明）。
func (p *RemotePlugin) Descriptor() tools.Descriptor {
	return tools.Descriptor{
		Type:        ToolTypeRemote,
		Label:       "外部工具服务",
		Description: "通过通用 HTTP 协议调用外部工具/机器人服务；能力由 capabilities 配置声明，接入机器人等新工具无需重新编译平台。",
		Builtin:     true,
		ConfigFields: []tools.ConfigField{
			{
				Key:         "baseUrl",
				Label:       "Base URL",
				Kind:        tools.ConfigFieldKindString,
				Required:    true,
				Placeholder: "http://127.0.0.1:9000",
				Help:        "外部工具服务根地址（http/https）",
			},
			{
				Key:         "invokePath",
				Label:       "调用路径",
				Kind:        tools.ConfigFieldKindString,
				Default:     remoteDefaultInvokePath,
				Placeholder: remoteDefaultInvokePath,
				Help:        "请求发往 {baseUrl}{invokePath}，默认 /invoke",
			},
			{
				Key:         "apiKeyEnv",
				Label:       "API Key 环境变量",
				Kind:        tools.ConfigFieldKindString,
				Placeholder: "REMOTE_TOOL_API_KEY",
				Help:        "可选；填写环境变量名，非空时以 Authorization: Bearer 携带到外部服务",
			},
			{
				Key:     "timeoutSeconds",
				Label:   "超时（秒）",
				Kind:    tools.ConfigFieldKindNumber,
				Default: remoteDefaultTimeoutSeconds,
				Help:    "允许范围 1-600 秒",
			},
			{
				Key:         "capabilities",
				Label:       "能力声明",
				Kind:        tools.ConfigFieldKindJSON,
				Required:    true,
				Placeholder: `[{"name":"get_status","description":"获取机器人当前状态","inputSchema":{"type":"object","properties":{}}}]`,
				Help:        "JSON 数组；每项包含 name（字母数字下划线连字符，1-64 位且唯一）、description 与 inputSchema（JSON 对象）",
			},
		},
		DefaultConfig: mustRawJSON(map[string]any{
			"invokePath":     remoteDefaultInvokePath,
			"timeoutSeconds": remoteDefaultTimeoutSeconds,
			"capabilities":   []any{},
		}),
		Presets:      []tools.Preset{},
		Capabilities: []tools.Capability{},
	}
}

func parseRemoteConfig(raw json.RawMessage) (remoteConfig, error) {
	var rawCfg remoteRawConfig
	if err := tools.DecodeConfig(raw, &rawCfg); err != nil {
		return remoteConfig{}, fmt.Errorf("remote 配置格式错误: %w", err)
	}
	baseURL, err := validateHTTPBaseURL(rawCfg.BaseURL)
	if err != nil {
		return remoteConfig{}, err
	}
	invokePath := strings.TrimSpace(rawCfg.InvokePath)
	if invokePath == "" {
		invokePath = remoteDefaultInvokePath
	}
	if !strings.HasPrefix(invokePath, "/") {
		invokePath = "/" + invokePath
	}
	timeout := remoteDefaultTimeoutSeconds
	if rawCfg.TimeoutSeconds != nil {
		timeout = *rawCfg.TimeoutSeconds
	}
	if timeout < remoteMinTimeoutSeconds || timeout > remoteMaxTimeoutSeconds {
		return remoteConfig{}, fmt.Errorf("timeoutSeconds 必须在 %d 到 %d 之间，当前为 %d", remoteMinTimeoutSeconds, remoteMaxTimeoutSeconds, timeout)
	}
	if len(rawCfg.Capabilities) == 0 {
		return remoteConfig{}, errors.New("capabilities 不能为空，至少声明一个能力")
	}
	seen := make(map[string]bool, len(rawCfg.Capabilities))
	capabilities := make([]remoteCapability, 0, len(rawCfg.Capabilities))
	for i, capability := range rawCfg.Capabilities {
		name := strings.TrimSpace(capability.Name)
		if !remoteCapabilityNamePattern.MatchString(name) {
			return remoteConfig{}, fmt.Errorf("capabilities[%d].name %q 不合法，必须匹配 ^[a-zA-Z0-9_-]{1,64}$", i, capability.Name)
		}
		if seen[name] {
			return remoteConfig{}, fmt.Errorf("capabilities 中能力名 %q 重复", name)
		}
		seen[name] = true
		if capability.InputSchema == nil {
			return remoteConfig{}, fmt.Errorf("capabilities[%d](%s).inputSchema 必须是 JSON 对象", i, name)
		}
		capabilities = append(capabilities, remoteCapability{
			Name:        name,
			Description: strings.TrimSpace(capability.Description),
			InputSchema: capability.InputSchema,
		})
	}
	return remoteConfig{
		BaseURL:        baseURL,
		InvokePath:     invokePath,
		APIKeyEnv:      strings.TrimSpace(rawCfg.APIKeyEnv),
		TimeoutSeconds: timeout,
		Capabilities:   capabilities,
	}, nil
}

// ValidateConfig 严格校验并规范化 remote 工具配置。
func (p *RemotePlugin) ValidateConfig(raw json.RawMessage) (json.RawMessage, error) {
	cfg, err := parseRemoteConfig(raw)
	if err != nil {
		return nil, err
	}
	return tools.MarshalConfig(cfg)
}

// Build 按 Agent 快照构建外部工具服务实例。
func (p *RemotePlugin) Build(spec tools.AgentSpec) (tools.Tool, error) {
	cfg, err := parseRemoteConfig(spec.ToolConfig)
	if err != nil {
		return nil, err
	}
	return &remoteTool{cfg: cfg, spec: spec}, nil
}

type remoteTool struct {
	cfg  remoteConfig
	spec tools.AgentSpec
}

func (t *remoteTool) Capabilities() []tools.Capability {
	capabilities := make([]tools.Capability, 0, len(t.cfg.Capabilities))
	for _, capability := range t.cfg.Capabilities {
		schema := capability.InputSchema
		if schema == nil {
			schema = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		capabilities = append(capabilities, tools.Capability{
			Name:        capability.Name,
			Description: capability.Description,
			InputSchema: schema,
		})
	}
	return capabilities
}

type remoteInvokeRequest struct {
	Capability string               `json:"capability"`
	Arguments  json.RawMessage      `json:"arguments"`
	Agent      remoteAgentPayload   `json:"agent"`
	Context    remoteContextPayload `json:"context"`
}

type remoteAgentPayload struct {
	AgentID          string `json:"agentId"`
	Name             string `json:"name"`
	Role             string `json:"role"`
	Responsibilities string `json:"responsibilities"`
	SystemPrompt     string `json:"systemPrompt"`
	ToolType         string `json:"toolType"`
	Model            string `json:"model"`
}

type remoteContextPayload struct {
	MeetingID        string                       `json:"meetingId"`
	Topic            string                       `json:"topic"`
	Agenda           string                       `json:"agenda"`
	Protocol         string                       `json:"protocol"`
	PhaseKey         string                       `json:"phaseKey"`
	PhaseName        string                       `json:"phaseName"`
	Goal             string                       `json:"goal"`
	Instructions     string                       `json:"instructions"`
	Transcript       []tools.TranscriptEntry      `json:"transcript"`
	PriorArtifacts   []tools.PhaseArtifactSummary `json:"priorArtifacts"`
	UnresolvedIssues []string                     `json:"unresolvedIssues"`
}

type remoteInvokeResponse struct {
	Text string          `json:"text"`
	Data json.RawMessage `json:"data,omitempty"`
}

func (t *remoteTool) Invoke(ctx context.Context, req tools.Invocation) (tools.Result, error) {
	capabilityName := strings.TrimSpace(req.Capability)
	found := false
	for _, capability := range t.cfg.Capabilities {
		if capability.Name == capabilityName {
			found = true
			break
		}
	}
	if !found {
		return tools.Result{}, fmt.Errorf("remote 工具不支持能力 %q", req.Capability)
	}

	args := bytes.TrimSpace(req.Arguments)
	if len(args) == 0 {
		args = []byte("{}")
	}
	if !json.Valid(args) {
		return tools.Result{}, fmt.Errorf("remote 工具参数不是合法 JSON")
	}

	spec := effectiveAgentSpec(t.spec, req.Agent)
	toolType := strings.TrimSpace(spec.ToolType)
	if toolType == "" {
		toolType = ToolTypeRemote
	}
	callCtx := req.Context
	transcript := make([]tools.TranscriptEntry, 0, len(callCtx.Transcript))
	transcript = append(transcript, callCtx.Transcript...)
	artifacts := make([]tools.PhaseArtifactSummary, 0, len(callCtx.PriorArtifacts))
	artifacts = append(artifacts, callCtx.PriorArtifacts...)
	issues := make([]string, 0, len(callCtx.UnresolvedIssues))
	issues = append(issues, callCtx.UnresolvedIssues...)

	payload := remoteInvokeRequest{
		Capability: capabilityName,
		Arguments:  json.RawMessage(args),
		Agent: remoteAgentPayload{
			AgentID:          spec.AgentID,
			Name:             spec.Name,
			Role:             spec.Role,
			Responsibilities: spec.Responsibilities,
			SystemPrompt:     spec.SystemPrompt,
			ToolType:         toolType,
			Model:            spec.Model,
		},
		Context: remoteContextPayload{
			MeetingID:        callCtx.MeetingID,
			Topic:            callCtx.Topic,
			Agenda:           callCtx.Agenda,
			Protocol:         callCtx.Protocol,
			PhaseKey:         callCtx.PhaseKey,
			PhaseName:        callCtx.PhaseName,
			Goal:             callCtx.Goal,
			Instructions:     callCtx.Instructions,
			Transcript:       transcript,
			PriorArtifacts:   artifacts,
			UnresolvedIssues: issues,
		},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return tools.Result{}, fmt.Errorf("remote 工具构造请求失败: %w", err)
	}

	targetURL := strings.TrimRight(t.cfg.BaseURL, "/") + t.cfg.InvokePath
	runCtx, cancel := context.WithTimeout(ctx, time.Duration(t.cfg.TimeoutSeconds)*time.Second)
	defer cancel()

	httpReq, err := http.NewRequestWithContext(runCtx, http.MethodPost, targetURL, bytes.NewReader(body))
	if err != nil {
		return tools.Result{}, fmt.Errorf("remote 工具构造请求失败: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	if t.cfg.APIKeyEnv != "" {
		apiKey := strings.TrimSpace(os.Getenv(t.cfg.APIKeyEnv))
		if apiKey == "" {
			return tools.Result{}, fmt.Errorf("remote 工具缺少 API Key：环境变量 %s 未设置", t.cfg.APIKeyEnv)
		}
		httpReq.Header.Set("Authorization", "Bearer "+apiKey)
	}

	client := &http.Client{}
	resp, err := client.Do(httpReq)
	if err != nil {
		if parentErr := ctx.Err(); parentErr != nil {
			return tools.Result{}, fmt.Errorf("remote 工具调用已取消: %w", parentErr)
		}
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			return tools.Result{}, fmt.Errorf("remote 工具调用超时（%d 秒）", t.cfg.TimeoutSeconds)
		}
		return tools.Result{}, fmt.Errorf("remote 工具请求失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, remoteMaxErrorSnippetBytes))
		snippet = bytes.TrimSpace(snippet)
		if len(snippet) == 0 {
			return tools.Result{}, fmt.Errorf("remote 工具返回状态码 %d", resp.StatusCode)
		}
		return tools.Result{}, fmt.Errorf("remote 工具返回状态码 %d：%s", resp.StatusCode, string(snippet))
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, remoteMaxResponseBytes+1))
	if err != nil {
		if parentErr := ctx.Err(); parentErr != nil {
			return tools.Result{}, fmt.Errorf("remote 工具调用已取消: %w", parentErr)
		}
		return tools.Result{}, fmt.Errorf("remote 工具读取响应失败: %w", err)
	}
	if len(data) > remoteMaxResponseBytes {
		return tools.Result{}, fmt.Errorf("remote 工具响应超过 %d 字节限制", remoteMaxResponseBytes)
	}

	var parsed remoteInvokeResponse
	if err := json.Unmarshal(data, &parsed); err != nil {
		return tools.Result{}, fmt.Errorf("remote 工具响应不是合法 JSON: %w", err)
	}
	text := strings.TrimSpace(parsed.Text)
	rawData := bytes.TrimSpace(parsed.Data)
	hasData := len(rawData) > 0 && !bytes.Equal(rawData, []byte("null"))
	if text == "" && !hasData {
		return tools.Result{}, errors.New("remote 工具响应内容为空")
	}
	result := tools.Result{Text: text}
	if hasData {
		result.Data = json.RawMessage(rawData)
	}
	return result, nil
}
