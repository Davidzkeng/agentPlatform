package core

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"agentplatform/internal/llm"
)

const routeSystemPrompt = `你是会议协议路由器。请根据会议议题与议程，从以下 4 种会议协议中选择最合适的一种：
- planning：计划、排期、步骤、安排；固定 4 阶段 frame(目标与约束) → propose(方案与分工) → challenge(风险与依赖) → converge(计划收敛)。
- problem_solving：诊断问题、找根因、提出修复；固定 4 阶段 frame(现象与信息) → propose(根因假设) → challenge(验证与方案比较) → converge(修复计划收敛)。
- verification：规则、证据、主张、一致性核验；固定 4 阶段 frame(主张与证据) → propose(逐条核验) → challenge(反例与冲突) → converge(结论与置信度)。
- decision_selection：多选项、标准、约束下选择；固定 4 阶段 frame(选项与标准) → propose(选项论证) → challenge(权衡与质询) → converge(选择与理由)。
只输出严格 JSON，不要包含其他文字：{"protocol":"planning|problem_solving|verification|decision_selection","reason":"选择该协议的简要中文理由"}`

type routeKeywordRule struct {
	protocol string
	label    string
	keywords []string
}

var routeKeywordRules = []routeKeywordRule{
	{protocol: "planning", label: "计划类", keywords: []string{"计划", "排期", "里程碑"}},
	{protocol: "problem_solving", label: "问题排查类", keywords: []string{"故障", "报错", "根因", "排查"}},
	{protocol: "verification", label: "核验类", keywords: []string{"验证", "规则", "证据", "一致性", "检查"}},
	{protocol: "decision_selection", label: "决策类", keywords: []string{"选型", "对比", "选择", "决策"}},
}

// RouteProtocol 根据议题与议程选择会议协议并返回理由。
// 优先调用 LLM 输出严格 JSON；无 client、调用失败或输出非法时走关键词规则兜底。
// 永远返回合法协议与非空理由，不返回 error。
func RouteProtocol(ctx context.Context, client llm.Client, topic, agenda string) (protocol, reason string) {
	topic = strings.TrimSpace(topic)
	agenda = strings.TrimSpace(agenda)

	if client == nil {
		return fallbackRoute(topic, agenda, "未配置 LLM，使用关键词规则路由：")
	}

	p, r, ok := routeWithLLM(ctx, client, topic, agenda)
	if ok {
		return p, r
	}
	return fallbackRoute(topic, agenda, "LLM 路由失败或输出非法，回退关键词规则：")
}

func routeWithLLM(ctx context.Context, client llm.Client, topic, agenda string) (protocol, reason string, ok bool) {
	out, err := client.Chat(ctx, llm.ChatRequest{
		Kind:        llm.KindRoute,
		Temperature: 0,
		Messages: []llm.Message{
			{Role: "system", Content: routeSystemPrompt},
			{Role: "user", Content: buildRouteUserPrompt(topic, agenda)},
		},
		Hints: llm.RequestHints{Topic: topic},
	})
	if err != nil {
		return "", "", false
	}

	raw := extractJSONObject(out)
	var resp struct {
		Protocol string `json:"protocol"`
		Reason   string `json:"reason"`
	}
	if err := json.Unmarshal([]byte(raw), &resp); err != nil {
		return "", "", false
	}
	p := strings.TrimSpace(resp.Protocol)
	r := strings.TrimSpace(resp.Reason)
	if _, exists := GetProtocol(p); !exists || r == "" {
		return "", "", false
	}
	return p, r, true
}

func buildRouteUserPrompt(topic, agenda string) string {
	var b strings.Builder
	b.WriteString("请为以下会议选择协议并说明理由：\n")
	b.WriteString("议题：")
	b.WriteString(topic)
	b.WriteString("\n")
	if agenda != "" {
		b.WriteString("议程：")
		b.WriteString(agenda)
		b.WriteString("\n")
	}
	b.WriteString("\n可选协议说明：\n")
	for _, p := range AllProtocols() {
		b.WriteString(fmt.Sprintf("- %s（%s）：%s\n", p.Key, p.Name, p.Description))
	}
	b.WriteString("\n请仅输出 JSON：{\"protocol\":\"...\",\"reason\":\"...\"}")
	return b.String()
}

func fallbackRoute(topic, agenda, prefix string) (string, string) {
	text := topic + "\n" + agenda
	displayTopic := truncateRunes(topic, 40)
	if displayTopic == "" {
		displayTopic = "本次会议议题"
	}

	for _, rule := range routeKeywordRules {
		for _, kw := range rule.keywords {
			if strings.Contains(text, kw) {
				reason := fmt.Sprintf("%s议题「%s」命中%s关键词「%s」，选择 %s 协议", prefix, displayTopic, rule.label, kw, rule.protocol)
				return rule.protocol, reason
			}
		}
	}
	reason := fmt.Sprintf("%s议题「%s」未命中特定协议关键词，默认使用 %s 协议", prefix, displayTopic, DefaultProtocol)
	return DefaultProtocol, reason
}

// extractJSONObject 从 LLM 输出中提取 JSON 对象文本（支持 ```json 代码块与前后说明文字）。
func extractJSONObject(out string) string {
	s := strings.TrimSpace(out)
	if s == "" {
		return s
	}
	// 优先处理 ```json ... ``` 代码块。
	if idx := strings.Index(s, "```"); idx >= 0 {
		rest := s[idx+3:]
		if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
			rest = rest[nl+1:]
		} else {
			rest = strings.TrimPrefix(rest, "json")
		}
		if end := strings.Index(rest, "```"); end >= 0 {
			rest = rest[:end]
		}
		s = strings.TrimSpace(rest)
	}
	start := strings.Index(s, "{")
	end := strings.LastIndex(s, "}")
	if start >= 0 && end > start {
		return s[start : end+1]
	}
	return s
}

func truncateRunes(s string, max int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= max {
		return string(r)
	}
	return string(r[:max]) + "…"
}
