package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"agentplatform/internal/store"
	"agentplatform/internal/tools"
)

// robotGatewayPlugin 是 P10 插拔性验证用的「外部机器人网关」第三方插件：
// 仅通过 tools.Plugin SPI 在测试中编译期注册，不修改引擎/存储/前端任何代码。
type robotGatewayPlugin struct{}

type robotGatewayConfig struct {
	BaseURL        string `json:"baseUrl"`
	TimeoutSeconds int    `json:"timeoutSeconds"`
}

func robotGatewayCapabilities() []tools.Capability {
	return []tools.Capability{
		{
			Name:        "get_status",
			Description: "查询机器人当前状态（电量/位置/任务）",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
		},
		{
			Name:        "perform_skill",
			Description: "让机器人执行一个技能（如导航、巡检、抓取）",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"skill": map[string]any{"type": "string", "description": "技能名称"},
					"params": map[string]any{
						"type":                 "object",
						"additionalProperties": true,
					},
				},
				"required": []string{"skill"},
			},
		},
	}
}

func (p *robotGatewayPlugin) Descriptor() tools.Descriptor {
	return tools.Descriptor{
		Type:        "robot-gateway",
		Label:       "机器人网关（P10 插拔验证）",
		Description: "通过 HTTP 调用外部机器人网关，查询状态或下发技能；第三方插件示例。",
		Builtin:     false,
		ConfigFields: []tools.ConfigField{
			{
				Key: "baseUrl", Label: "机器人网关地址", Kind: tools.ConfigFieldKindString,
				Placeholder: "http://robot-gateway.local:8080", Required: true,
				Help: "网关基础地址，插件会向 {baseUrl}/invoke 发送调用",
			},
			{
				Key: "timeoutSeconds", Label: "超时（秒）", Kind: tools.ConfigFieldKindNumber,
				Default: 10, Help: "1-60 秒，默认 10",
			},
		},
		DefaultConfig: json.RawMessage(`{"baseUrl":"http://robot-gateway.local:8080","timeoutSeconds":10}`),
		Capabilities:  robotGatewayCapabilities(),
	}
}

func (p *robotGatewayPlugin) ValidateConfig(raw json.RawMessage) (json.RawMessage, error) {
	var cfg robotGatewayConfig
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &cfg); err != nil {
			return nil, fmt.Errorf("配置必须是 JSON 对象: %w", err)
		}
	}
	cfg.BaseURL = strings.TrimSpace(cfg.BaseURL)
	if cfg.BaseURL == "" {
		return nil, fmt.Errorf("baseUrl 不能为空")
	}
	if !strings.HasPrefix(cfg.BaseURL, "http://") && !strings.HasPrefix(cfg.BaseURL, "https://") {
		return nil, fmt.Errorf("baseUrl 必须以 http:// 或 https:// 开头")
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	if cfg.TimeoutSeconds == 0 {
		cfg.TimeoutSeconds = 10
	}
	if cfg.TimeoutSeconds < 1 || cfg.TimeoutSeconds > 60 {
		return nil, fmt.Errorf("timeoutSeconds 必须在 1 到 60 之间，当前为 %d", cfg.TimeoutSeconds)
	}
	out, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	return out, nil
}

type robotGatewayTool struct {
	cfg robotGatewayConfig
}

func (t *robotGatewayTool) Capabilities() []tools.Capability {
	return robotGatewayCapabilities()
}

func (t *robotGatewayTool) Invoke(_ context.Context, inv tools.Invocation) (tools.Result, error) {
	// 测试插件不发起真实 HTTP；真实链路在 p10.sh 中由 remote 插件 + httptest/本地模拟网关验证。
	return tools.Result{
		Text: fmt.Sprintf("ROBOT_GATEWAY_OK capability=%s meeting=%s topic=%s base=%s",
			inv.Capability, inv.Context.MeetingID, inv.Context.Topic, t.cfg.BaseURL),
	}, nil
}

func (p *robotGatewayPlugin) Build(spec tools.AgentSpec) (tools.Tool, error) {
	var cfg robotGatewayConfig
	if err := json.Unmarshal(spec.ToolConfig, &cfg); err != nil {
		return nil, err
	}
	return &robotGatewayTool{cfg: cfg}, nil
}

// TestP10CustomRobotPluginAppearsInToolTypesAndAgentAndMeetingAPI 证明：
// 仅注册一个全新的第三方插件类型（robot-gateway），/api/tool-types、Agent CRUD、
// 会议 toolAgentIds 快照与校验链路即可直接复用，无需修改路由/DTO/存储/前端。
func TestP10CustomRobotPluginAppearsInToolTypesAndAgentAndMeetingAPI(t *testing.T) {
	robot := &robotGatewayPlugin{}
	a := newTestAPIWith(t, func(d *Deps) {
		if err := d.Tools.Register(robot); err != nil {
			t.Fatalf("register custom robot plugin: %v", err)
		}
	})

	// 1) /api/tool-types 动态出现新插件描述符（前端动态表单无需发版即可渲染）。
	rec := a.do(http.MethodGet, "/api/tool-types", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("tool-types status = %d: %s", rec.Code, rec.Body.String())
	}
	var typesResp toolTypesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &typesResp); err != nil {
		t.Fatalf("decode tool-types: %v", err)
	}
	var found *tools.Descriptor
	for i := range typesResp.ToolTypes {
		if typesResp.ToolTypes[i].Type == "robot-gateway" {
			found = &typesResp.ToolTypes[i]
			break
		}
	}
	if found == nil {
		t.Fatalf("tool-types 未包含自定义 robot-gateway: %+v", typesResp.ToolTypes)
	}
	if found.Builtin {
		t.Errorf("第三方插件 descriptor.builtin 应为 false: %+v", found)
	}
	if len(found.ConfigFields) != 2 || found.ConfigFields[0].Key != "baseUrl" || !found.ConfigFields[0].Required {
		t.Errorf("robot-gateway configFields mismatch: %+v", found.ConfigFields)
	}
	if len(found.Capabilities) != 2 ||
		found.Capabilities[0].Name != "get_status" || found.Capabilities[1].Name != "perform_skill" {
		t.Errorf("robot-gateway capabilities mismatch: %+v", found.Capabilities)
	}

	// 2) Agent 创建/持久化/校验直接复用通用 toolType/toolConfig 字段。
	rec = a.do(http.MethodPost, "/api/agents", map[string]any{
		"name":       "P10 机器人网关",
		"role":       "实体机器人执行器",
		"toolType":   "robot-gateway",
		"toolConfig": map[string]any{"baseUrl": "http://robot-gateway.local:8080/"},
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create robot agent status = %d: %s", rec.Code, rec.Body.String())
	}
	robotAgent := decodeBody[store.Agent](t, rec)
	if robotAgent.ToolType != "robot-gateway" {
		t.Fatalf("agent toolType = %q, want robot-gateway", robotAgent.ToolType)
	}
	var persistedCfg robotGatewayConfig
	if err := json.Unmarshal(robotAgent.ToolConfig, &persistedCfg); err != nil {
		t.Fatalf("decode persisted toolConfig: %v (%s)", err, robotAgent.ToolConfig)
	}
	if persistedCfg.BaseURL != "http://robot-gateway.local:8080" || persistedCfg.TimeoutSeconds != 10 {
		t.Errorf("normalized toolConfig mismatch: %+v", persistedCfg)
	}

	// 非法配置被插件自身 ValidateConfig 拒绝（400），错误经通用错误映射返回。
	rec = a.do(http.MethodPost, "/api/agents", map[string]any{
		"name":       "P10 非法机器人",
		"role":       "实体机器人执行器",
		"toolType":   "robot-gateway",
		"toolConfig": map[string]any{"baseUrl": "ftp://robot-gateway.local"},
	})
	assertErrorResponse(t, rec, http.StatusBadRequest, ErrorCodeBadRequest)
	if !strings.Contains(rec.Body.String(), "baseUrl") {
		t.Errorf("错误信息应来自自定义插件校验，实际: %s", rec.Body.String())
	}

	// 3) 会议创建直接接受新类型工具并写入 meeting_tools 快照，无需改会议 API。
	f := setupMeetingFixture(t, a)
	rec = a.do(http.MethodPost, "/api/environments/"+f.env.ID+"/meetings", map[string]any{
		"topic":               "P10 机器人巡检方案专家评估",
		"protocol":            store.ProtocolPlanning,
		"participantAgentIds": []string{f.host.ID, f.pm.ID},
		"hostAgentId":         f.host.ID,
		"toolAgentIds":        []string{robotAgent.ID},
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create meeting with robot tool status = %d: %s", rec.Code, rec.Body.String())
	}
	detail := decodeBody[store.MeetingDetail](t, rec)
	if len(detail.Tools) != 1 {
		t.Fatalf("tools len = %d, want 1: %+v", len(detail.Tools), detail.Tools)
	}
	mt := detail.Tools[0]
	if mt.ToolType != "robot-gateway" || mt.AgentID != robotAgent.ID || mt.Name != "P10 机器人网关" ||
		mt.OrderIndex != 0 || mt.MeetingID != detail.ID {
		t.Errorf("meeting tool snapshot mismatch: %+v", mt)
	}
	var snapCfg robotGatewayConfig
	if err := json.Unmarshal(mt.ToolConfig, &snapCfg); err != nil {
		t.Fatalf("decode snapshot toolConfig: %v (%s)", err, mt.ToolConfig)
	}
	if snapCfg.BaseURL != "http://robot-gateway.local:8080" {
		t.Errorf("snapshot baseUrl = %q", snapCfg.BaseURL)
	}
}
