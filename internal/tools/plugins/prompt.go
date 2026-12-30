package plugins

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"agentplatform/internal/tools"
)

const consultCapabilityName = "consult"

func mustRawJSON(v any) json.RawMessage {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(fmt.Sprintf("plugins: marshal static JSON: %v", err))
	}
	return json.RawMessage(raw)
}

func consultCapability() tools.Capability {
	return tools.Capability{
		Name:        consultCapabilityName,
		Description: "向该工具智能体咨询一个具体问题，获取其专业视角的意见与建议。",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"question": map[string]any{
					"type":        "string",
					"description": "需要咨询的具体问题",
				},
			},
			"required": []string{"question"},
		},
	}
}

func consultCapabilities() []tools.Capability {
	return []tools.Capability{consultCapability()}
}

type consultArguments struct {
	Question string `json:"question"`
}

func parseConsultArguments(raw json.RawMessage) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return "", errors.New("缺少参数 question")
	}
	var args consultArguments
	if err := json.Unmarshal(trimmed, &args); err != nil {
		return "", fmt.Errorf("参数不是合法 JSON: %w", err)
	}
	question := strings.TrimSpace(args.Question)
	if question == "" {
		return "", errors.New("参数 question 不能为空")
	}
	return question, nil
}

func consultToolInstruction() string {
	return "你正在作为会议中的工具智能体被调用，请围绕咨询问题给出聚焦、可执行的建议，控制在 2-4 句，不要复述整段会议上下文。"
}

// effectiveAgentSpec 合并 Build 时的快照与 Invocation 携带的 Agent 信息（非空字段优先）。
func effectiveAgentSpec(built, invoked tools.AgentSpec) tools.AgentSpec {
	out := built
	if v := strings.TrimSpace(invoked.AgentID); v != "" {
		out.AgentID = v
	}
	if v := strings.TrimSpace(invoked.Name); v != "" {
		out.Name = v
	}
	if v := strings.TrimSpace(invoked.Role); v != "" {
		out.Role = v
	}
	if v := strings.TrimSpace(invoked.Responsibilities); v != "" {
		out.Responsibilities = v
	}
	if v := strings.TrimSpace(invoked.SystemPrompt); v != "" {
		out.SystemPrompt = v
	}
	if v := strings.TrimSpace(invoked.ToolType); v != "" {
		out.ToolType = v
	}
	if len(bytes.TrimSpace(invoked.ToolConfig)) > 0 {
		out.ToolConfig = invoked.ToolConfig
	}
	if v := strings.TrimSpace(invoked.Model); v != "" {
		out.Model = v
	}
	if invoked.Temperature != 0 {
		out.Temperature = invoked.Temperature
	}
	return out
}

func buildConsultSystemPrompt(spec tools.AgentSpec, extra string) string {
	var b strings.Builder
	name := strings.TrimSpace(spec.Name)
	role := strings.TrimSpace(spec.Role)
	switch {
	case name != "" && role != "":
		fmt.Fprintf(&b, "你是%s（%s）。\n", name, role)
	case name != "":
		fmt.Fprintf(&b, "你是%s。\n", name)
	case role != "":
		fmt.Fprintf(&b, "你的角色是%s。\n", role)
	}
	if resp := strings.TrimSpace(spec.Responsibilities); resp != "" {
		fmt.Fprintf(&b, "职责：%s\n", resp)
	}
	if sp := strings.TrimSpace(spec.SystemPrompt); sp != "" {
		b.WriteString(sp)
		b.WriteString("\n")
	}
	if instruction := strings.TrimSpace(extra); instruction != "" {
		b.WriteString(instruction)
	}
	if strings.TrimSpace(b.String()) == "" {
		b.WriteString("你是会议中的工具智能体。")
	}
	return strings.TrimSpace(b.String())
}

func buildConsultUserPrompt(ctx tools.CallContext, question string) string {
	var b strings.Builder
	writeCallContext(&b, ctx)
	if b.Len() > 0 {
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "【咨询问题】\n%s", strings.TrimSpace(question))
	return strings.TrimSpace(b.String())
}

// buildConsultPrompt 将系统提示与会议上下文/问题拼为单个完整提示（供 CLI 子进程等使用）。
func buildConsultPrompt(spec tools.AgentSpec, ctx tools.CallContext, question, extra string) string {
	system := buildConsultSystemPrompt(spec, extra)
	user := buildConsultUserPrompt(ctx, question)
	var b strings.Builder
	b.WriteString(system)
	b.WriteString("\n\n")
	b.WriteString(user)
	return b.String()
}

func writeCallContext(b *strings.Builder, ctx tools.CallContext) {
	var meeting strings.Builder
	writeField := func(label, value string) {
		if v := strings.TrimSpace(value); v != "" {
			fmt.Fprintf(&meeting, "%s：%s\n", label, v)
		}
	}
	writeField("议题", ctx.Topic)
	writeField("议程", ctx.Agenda)
	writeField("协议", ctx.Protocol)

	phase := strings.TrimSpace(ctx.PhaseName)
	phaseKey := strings.TrimSpace(ctx.PhaseKey)
	switch {
	case phase != "" && phaseKey != "":
		fmt.Fprintf(&meeting, "当前阶段：%s（%s）\n", phase, phaseKey)
	case phase != "":
		fmt.Fprintf(&meeting, "当前阶段：%s\n", phase)
	case phaseKey != "":
		fmt.Fprintf(&meeting, "当前阶段：%s\n", phaseKey)
	}
	writeField("阶段目标", ctx.Goal)
	writeField("阶段指令", ctx.Instructions)
	if meeting.Len() > 0 {
		b.WriteString("【会议上下文】\n")
		b.WriteString(meeting.String())
	}

	if len(ctx.PriorArtifacts) > 0 {
		var artifacts strings.Builder
		for _, a := range ctx.PriorArtifacts {
			title := strings.TrimSpace(a.PhaseName)
			if title == "" {
				title = strings.TrimSpace(a.PhaseKey)
			}
			if title == "" {
				title = "阶段产物"
			}
			fmt.Fprintf(&artifacts, "- %s：%s", title, strings.TrimSpace(a.Summary))
			if len(a.KeyFindings) > 0 {
				fmt.Fprintf(&artifacts, "（关键发现：%s）", strings.Join(a.KeyFindings, "；"))
			}
			if len(a.Decisions) > 0 {
				fmt.Fprintf(&artifacts, "（决议：%s）", strings.Join(a.Decisions, "；"))
			}
			if len(a.UnresolvedIssues) > 0 {
				fmt.Fprintf(&artifacts, "（未决问题：%s）", strings.Join(a.UnresolvedIssues, "；"))
			}
			artifacts.WriteString("\n")
		}
		if artifacts.Len() > 0 {
			b.WriteString("【阶段产物】\n")
			b.WriteString(artifacts.String())
		}
	}

	if len(ctx.UnresolvedIssues) > 0 {
		var issues strings.Builder
		for _, issue := range ctx.UnresolvedIssues {
			if trimmed := strings.TrimSpace(issue); trimmed != "" {
				fmt.Fprintf(&issues, "- %s\n", trimmed)
			}
		}
		if issues.Len() > 0 {
			b.WriteString("【未决问题】\n")
			b.WriteString(issues.String())
		}
	}

	if len(ctx.Transcript) > 0 {
		var transcript strings.Builder
		for _, entry := range ctx.Transcript {
			content := strings.TrimSpace(entry.Content)
			if content == "" {
				continue
			}
			speaker := strings.TrimSpace(entry.SenderName)
			if speaker == "" {
				speaker = strings.TrimSpace(entry.Role)
			}
			if speaker == "" {
				speaker = strings.TrimSpace(entry.SenderType)
			}
			if speaker == "" {
				speaker = "发言"
			}
			meta := speaker
			if role := strings.TrimSpace(entry.Role); role != "" && role != speaker {
				meta += "（" + role + "）"
			}
			if phaseKey := strings.TrimSpace(entry.PhaseKey); phaseKey != "" {
				meta = phaseKey + " " + meta
			}
			fmt.Fprintf(&transcript, "- %s：%s\n", meta, content)
		}
		if transcript.Len() > 0 {
			b.WriteString("【讨论记录】\n")
			b.WriteString(transcript.String())
		}
	}
}

func validateHTTPBaseURL(raw string) (string, error) {
	base := strings.TrimSpace(raw)
	if base == "" {
		return "", errors.New("baseUrl 不能为空")
	}
	u, err := url.Parse(base)
	if err != nil {
		return "", fmt.Errorf("baseUrl 不是合法 URL: %v", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("baseUrl 仅支持 http 或 https，当前为 %q", u.Scheme)
	}
	if strings.TrimSpace(u.Host) == "" {
		return "", errors.New("baseUrl 缺少主机名")
	}
	return strings.TrimRight(base, "/"), nil
}

func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}
