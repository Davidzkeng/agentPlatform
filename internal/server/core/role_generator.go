package core

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"agentplatform/internal/llm"
)

// GeneratedRole 是自动生成的一个互补角色（用于 roleMode=auto 的参与人快照）。
type GeneratedRole struct {
	Name             string `json:"name"`
	Role             string `json:"role"`
	Responsibilities string `json:"responsibilities"`
	SystemPrompt     string `json:"systemPrompt"`
}

// 自动角色数量范围。
const (
	MinAutoRoleCount     = 2
	MaxAutoRoleCount     = 8
	DefaultAutoRoleCount = 4
)

const roleSystemPrompt = `你是会议角色设计师。请根据会议协议、议题与议程，生成互补且不重复的参会角色。
每个角色必须包含非空的 name、role、responsibilities、systemPrompt：
- name：角色名称（如「产品经理」）；
- role：角色定位（如「产品经理」）；
- responsibilities：职责分工，说明在会议中负责关注与产出的内容；
- systemPrompt：该角色的系统提示词，指导其在会议各阶段如何发言。
只输出严格 JSON，不要包含其他文字：{"roles":[{"name":"","role":"","responsibilities":"","systemPrompt":""}]}`

var roleTemplates = []GeneratedRole{
	{
		Name:             "产品经理",
		Role:             "产品经理",
		Responsibilities: "明确用户需求与产品目标，梳理优先级与验收标准。",
		SystemPrompt:     "你是产品经理，请从用户价值与需求优先级出发发言，聚焦目标与范围，避免范围蔓延。",
	},
	{
		Name:             "技术负责人",
		Role:             "技术负责人",
		Responsibilities: "评估技术可行性、实现成本与依赖，给出可落地的技术方案。",
		SystemPrompt:     "你是技术负责人，请从技术可行性、实现成本与稳定性出发发言，给出可执行的方案与风险预案。",
	},
	{
		Name:             "架构师",
		Role:             "架构师",
		Responsibilities: "把控整体架构与关键接口，识别技术风险与扩展性约束。",
		SystemPrompt:     "你是架构师，请关注系统架构、接口契约与依赖关系，指出潜在的结构性风险。",
	},
	{
		Name:             "测试负责人",
		Role:             "测试负责人",
		Responsibilities: "制定验收标准与回归范围，识别边界场景与质量风险。",
		SystemPrompt:     "你是测试负责人，请从验收标准、边界场景与回归风险出发发言，推动补充可验证的证据。",
	},
	{
		Name:             "风险评审",
		Role:             "风险评审",
		Responsibilities: "审视方案的风险、反例与合规约束，提出缓释建议。",
		SystemPrompt:     "你是风险评审，请重点审视风险、反例与依赖，指出被忽略的隐患并给出缓释建议。",
	},
	{
		Name:             "运营专家",
		Role:             "运营专家",
		Responsibilities: "评估上线运营、推广与用户反馈闭环，提出运营侧需求。",
		SystemPrompt:     "你是运营专家，请从上线运营、用户沟通与反馈闭环出发发言，确保方案可落地推广。",
	},
	{
		Name:             "数据分析师",
		Role:             "数据分析师",
		Responsibilities: "定义关键指标与度量方式，用数据支撑判断与复盘。",
		SystemPrompt:     "你是数据分析师，请关注关键指标、度量口径与数据证据，为决策提供量化依据。",
	},
	{
		Name:             "记录员",
		Role:             "记录员",
		Responsibilities: "记录讨论要点、决议与未决问题，整理阶段产物与待办。",
		SystemPrompt:     "你是记录员，请客观记录共识、分歧与未决问题，确保阶段产物准确完整、可追溯。",
	},
}

// GenerateRoles 生成 count 个互补角色（count 会被 clamp 到 2–8）。
// 优先调用 LLM 输出严格 JSON；无 client、失败、数量不符或字段为空时回退到内置模板。
// 永远返回 count 个字段齐全的角色。
func GenerateRoles(ctx context.Context, client llm.Client, protocol, topic, agenda string, count int) []GeneratedRole {
	count = clampRoleCount(count)

	if client != nil {
		if roles, ok := generateRolesWithLLM(ctx, client, protocol, topic, agenda, count); ok {
			return roles
		}
	}
	return fallbackRoles(count)
}

func clampRoleCount(count int) int {
	if count < MinAutoRoleCount {
		return MinAutoRoleCount
	}
	if count > MaxAutoRoleCount {
		return MaxAutoRoleCount
	}
	return count
}

func generateRolesWithLLM(ctx context.Context, client llm.Client, protocol, topic, agenda string, count int) ([]GeneratedRole, bool) {
	out, err := client.Chat(ctx, llm.ChatRequest{
		Kind:        llm.KindRoles,
		Temperature: 0,
		Messages: []llm.Message{
			{Role: "system", Content: roleSystemPrompt},
			{Role: "user", Content: buildRolesUserPrompt(protocol, topic, agenda, count)},
		},
		Hints: llm.RequestHints{
			Topic:     topic,
			RoleCount: count,
		},
	})
	if err != nil {
		return nil, false
	}

	raw := extractJSONObject(out)
	var resp struct {
		Roles []GeneratedRole `json:"roles"`
	}
	if err := json.Unmarshal([]byte(raw), &resp); err != nil {
		return nil, false
	}
	if len(resp.Roles) != count {
		return nil, false
	}

	roles := make([]GeneratedRole, 0, count)
	for _, role := range resp.Roles {
		role.Name = strings.TrimSpace(role.Name)
		role.Role = strings.TrimSpace(role.Role)
		role.Responsibilities = strings.TrimSpace(role.Responsibilities)
		role.SystemPrompt = strings.TrimSpace(role.SystemPrompt)
		if role.Name == "" || role.Role == "" || role.Responsibilities == "" || role.SystemPrompt == "" {
			return nil, false
		}
		roles = append(roles, role)
	}
	return roles, true
}

func buildRolesUserPrompt(protocol, topic, agenda string, count int) string {
	var b strings.Builder
	b.WriteString(fmt.Sprintf("请为以下会议生成 %d 个互补角色（角色数量：%d）。\n", count, count))
	b.WriteString("会议协议：")
	b.WriteString(protocol)
	b.WriteString("\n")
	if topic != "" {
		b.WriteString("议题：")
		b.WriteString(topic)
		b.WriteString("\n")
	}
	if agenda != "" {
		b.WriteString("议程：")
		b.WriteString(agenda)
		b.WriteString("\n")
	}
	b.WriteString("\n请仅输出 JSON：{\"roles\":[{\"name\":\"\",\"role\":\"\",\"responsibilities\":\"\",\"systemPrompt\":\"\"}]}")
	return b.String()
}

func fallbackRoles(count int) []GeneratedRole {
	roles := make([]GeneratedRole, 0, count)
	roles = append(roles, roleTemplates[:count]...)
	return roles
}
