package core

import (
	"fmt"
	"strings"

	"agentplatform/internal/llm"
	"agentplatform/internal/store"
)

const defaultMaxContextMessages = 40

const speechSystemPromptTemplate = `你是本次会议的参会智能体，请严格遵守以下身份与会议规则：
姓名：%s
角色：%s
分工：%s
你的系统提示词：%s

会议协议：%s
当前阶段：%s（%s）
阶段目标：%s
阶段指令：%s

发言约束：
1. 聚焦当前阶段的目标与指令，不要跳到其他阶段；
2. 按你的角色与分工发言，给出具体、可落地的观点；
3. 回应前文已有观点，避免重复他人内容；
4. 使用中文，纯文本输出，不要使用 Markdown 标题或代码块；
5. 每次发言不超过 300 字。`

const phaseArtifactSystemPrompt = `你是会议主持人兼记录员。当前阶段讨论已结束，请基于当前阶段发言、前序阶段产物与未决问题，提炼结构化阶段产物。
只输出严格 JSON，不要包含任何其他文字：
{"summary":"阶段小结","keyFindings":["关键发现"],"decisions":["决议"],"unresolvedIssues":["尚未解决的问题"]}
要求：summary 非空；各数组可为空数组；使用中文。`

const summarySystemPrompt = `你是会议主持人兼记录员。会议讨论已结束，请基于所有阶段产物、未决问题、参与人发言与完成检查项，生成最终会议总结。
只输出严格 JSON，不要包含任何其他文字：
{"summary":"","keyPoints":[],"decisions":[],"unresolvedIssues":[],"completionCheck":[{"item":"","passed":true,"note":""}],"actionItems":[{"title":"","description":"","assigneeAgentId":"","priority":"high|medium|low"}]}
要求：summary 非空；completionCheck 逐项匹配给定的完成检查项；actionItems 的 assigneeAgentId 必须来自参与人列表（或留空）；priority 只能是 high/medium/low；使用中文。`

// BuildSpeechPrompt 组装单个参与人单次发言的 LLM 请求。
// maxContextMessages 可选，缺省为 40。
func BuildSpeechPrompt(meeting store.Meeting, phase store.MeetingPhase, round int, participant store.MeetingParticipant, priorArtifacts []store.MeetingPhase, unresolvedIssues []store.UnresolvedIssue, recentMessages []store.Message, maxContextMessages ...int) llm.ChatRequest {
	maxCtx := defaultMaxContextMessages
	if len(maxContextMessages) > 0 && maxContextMessages[0] > 0 {
		maxCtx = maxContextMessages[0]
	}

	protocolLabel := meeting.Protocol
	if def, ok := GetProtocol(meeting.Protocol); ok {
		protocolLabel = def.Name
	}
	systemPrompt := strings.TrimSpace(participant.SystemPrompt)
	if systemPrompt == "" {
		systemPrompt = "（无额外系统提示词）"
	}
	responsibilities := strings.TrimSpace(participant.Responsibilities)
	if responsibilities == "" {
		responsibilities = "（未填写分工）"
	}
	phaseName := strings.TrimSpace(phase.PhaseName)
	if phaseName == "" {
		phaseName = phase.PhaseKey
	}

	system := fmt.Sprintf(
		speechSystemPromptTemplate,
		strings.TrimSpace(participant.Name),
		strings.TrimSpace(participant.Role),
		responsibilities,
		systemPrompt,
		protocolLabel,
		phaseName,
		phase.PhaseKey,
		strings.TrimSpace(phase.Goal),
		strings.TrimSpace(phase.Instructions),
	)

	var b strings.Builder
	b.WriteString("会议议题：")
	b.WriteString(strings.TrimSpace(meeting.Topic))
	b.WriteString("\n")
	if strings.TrimSpace(meeting.Agenda) != "" {
		b.WriteString("会议议程：")
		b.WriteString(strings.TrimSpace(meeting.Agenda))
		b.WriteString("\n")
	}
	b.WriteString("\n前序阶段产物：\n")
	b.WriteString(formatPriorArtifacts(priorArtifacts))
	b.WriteString("\n未决问题：\n")
	b.WriteString(formatUnresolvedIssues(unresolvedIssues))
	b.WriteString("\n最近发言：\n")
	b.WriteString(formatMessages(recentMessages, maxCtx))
	b.WriteString(fmt.Sprintf("\n现在请你作为「%s（%s）」在「%s（%s）」阶段第 %d 轮发言，只输出发言正文。",
		strings.TrimSpace(participant.Role), strings.TrimSpace(participant.Name), phaseName, phase.PhaseKey, round))

	return llm.ChatRequest{
		Kind: llm.KindSpeech,
		Messages: []llm.Message{
			{Role: "system", Content: system},
			{Role: "user", Content: b.String()},
		},
		Hints: llm.RequestHints{
			Topic:     meeting.Topic,
			PhaseKey:  phase.PhaseKey,
			PhaseName: phaseName,
			AgentName: participant.Name,
			AgentRole: participant.Role,
		},
	}
}

// ToolDescriptor 描述发言 LLM 可按需调用的一个工具能力。
type ToolDescriptor struct {
	Name        string
	Description string
}

// BuildToolGuidance 生成发言 system prompt 中的工具使用指引；无工具时返回空字符串。
func BuildToolGuidance(tools []ToolDescriptor) string {
	items := make([]ToolDescriptor, 0, len(tools))
	for _, t := range tools {
		name := strings.TrimSpace(t.Name)
		if name == "" {
			continue
		}
		items = append(items, ToolDescriptor{
			Name:        name,
			Description: strings.TrimSpace(t.Description),
		})
	}
	if len(items) == 0 {
		return ""
	}

	var b strings.Builder
	b.WriteString("可用工具：\n")
	for _, item := range items {
		if item.Description == "" {
			b.WriteString(fmt.Sprintf("- %s\n", item.Name))
			continue
		}
		b.WriteString(fmt.Sprintf("- %s：%s\n", item.Name, item.Description))
	}
	b.WriteString("工具使用指引：\n")
	b.WriteString("1. 需要外部视角、专业能力或补充信息时，可按需调用上述工具，不强制调用；\n")
	b.WriteString("2. 工具返回结果仅作参考，请结合会议上下文与你的角色判断；\n")
	b.WriteString("3. 无论是否调用工具，最终都要给出明确的结论与建议；\n")
	b.WriteString("4. 每轮最多调用 3 个工具，最多进行 2 轮工具调用。")
	return b.String()
}

// BuildPhaseArtifactPrompt 组装阶段产物合成的 LLM 请求。
func BuildPhaseArtifactPrompt(meeting store.Meeting, phase store.MeetingPhase, phaseMessages []store.Message, priorArtifacts []store.MeetingPhase, unresolvedIssues []store.UnresolvedIssue) llm.ChatRequest {
	phaseName := strings.TrimSpace(phase.PhaseName)
	if phaseName == "" {
		phaseName = phase.PhaseKey
	}

	var b strings.Builder
	b.WriteString("会议议题：")
	b.WriteString(strings.TrimSpace(meeting.Topic))
	b.WriteString("\n")
	if strings.TrimSpace(meeting.Agenda) != "" {
		b.WriteString("会议议程：")
		b.WriteString(strings.TrimSpace(meeting.Agenda))
		b.WriteString("\n")
	}
	b.WriteString(fmt.Sprintf("当前阶段：%s（%s）\n", phaseName, phase.PhaseKey))
	b.WriteString("阶段目标：")
	b.WriteString(strings.TrimSpace(phase.Goal))
	b.WriteString("\n阶段指令：")
	b.WriteString(strings.TrimSpace(phase.Instructions))
	b.WriteString("\n\n前序阶段产物：\n")
	b.WriteString(formatPriorArtifacts(priorArtifacts))
	b.WriteString("\n已有未决问题：\n")
	b.WriteString(formatUnresolvedIssues(unresolvedIssues))
	b.WriteString("\n当前阶段发言：\n")
	b.WriteString(formatMessages(phaseMessages, 0))
	b.WriteString("\n请仅输出阶段产物 JSON。")

	return llm.ChatRequest{
		Kind: llm.KindPhaseArtifact,
		Messages: []llm.Message{
			{Role: "system", Content: phaseArtifactSystemPrompt},
			{Role: "user", Content: b.String()},
		},
		Hints: llm.RequestHints{
			Topic:     meeting.Topic,
			PhaseKey:  phase.PhaseKey,
			PhaseName: phaseName,
			AgentRole: "会议主持人",
		},
	}
}

// BuildSummaryPrompt 组装最终总结的 LLM 请求。
// Hints.ParticipantIDs 仅填非空 AgentID（按参与人顺序去重）；Hints.CompletionCheckItems 填完成检查模板。
func BuildSummaryPrompt(meeting store.Meeting, participants []store.MeetingParticipant, phases []store.MeetingPhase, messages []store.Message, unresolvedIssues []store.UnresolvedIssue, completionChecks []string) llm.ChatRequest {
	participantIDs := make([]string, 0, len(participants))
	seenIDs := make(map[string]bool, len(participants))
	for _, p := range participants {
		id := strings.TrimSpace(p.AgentID)
		if id == "" || seenIDs[id] {
			continue
		}
		seenIDs[id] = true
		participantIDs = append(participantIDs, id)
	}

	var b strings.Builder
	b.WriteString("会议议题：")
	b.WriteString(strings.TrimSpace(meeting.Topic))
	b.WriteString("\n")
	if strings.TrimSpace(meeting.Agenda) != "" {
		b.WriteString("会议议程：")
		b.WriteString(strings.TrimSpace(meeting.Agenda))
		b.WriteString("\n")
	}

	b.WriteString("\n参与人列表：\n")
	if len(participants) == 0 {
		b.WriteString("（暂无）\n")
	}
	for _, p := range participants {
		agentID := strings.TrimSpace(p.AgentID)
		if agentID == "" {
			agentID = "无（自动生成角色）"
		}
		b.WriteString(fmt.Sprintf("- %s（%s，agentId=%s）\n", strings.TrimSpace(p.Name), strings.TrimSpace(p.Role), agentID))
	}

	b.WriteString("\n完成检查项：")
	checks := make([]string, 0, len(completionChecks))
	for _, c := range completionChecks {
		if s := strings.TrimSpace(c); s != "" {
			checks = append(checks, s)
		}
	}
	if len(checks) == 0 {
		b.WriteString("（无）")
	} else {
		b.WriteString(strings.Join(checks, "；"))
	}
	b.WriteString("\n")

	b.WriteString("\n各阶段产物：\n")
	b.WriteString(formatPriorArtifacts(phases))
	b.WriteString("\n未决问题：\n")
	b.WriteString(formatUnresolvedIssues(unresolvedIssues))
	b.WriteString("\n发言记录：\n")
	b.WriteString(formatMessages(messages, 0))
	b.WriteString("\n请输出最终总结 JSON。")

	return llm.ChatRequest{
		Kind: llm.KindSummary,
		Messages: []llm.Message{
			{Role: "system", Content: summarySystemPrompt},
			{Role: "user", Content: b.String()},
		},
		Hints: llm.RequestHints{
			Topic:                meeting.Topic,
			ParticipantIDs:       participantIDs,
			CompletionCheckItems: checks,
		},
	}
}

// trimRecentMessages 截断消息为最近 max 条，返回保留的消息与省略条数。
func trimRecentMessages(messages []store.Message, max int) ([]store.Message, int) {
	if max <= 0 {
		max = defaultMaxContextMessages
	}
	if len(messages) <= max {
		return messages, 0
	}
	omitted := len(messages) - max
	return messages[omitted:], omitted
}

// formatMessages 格式化消息为「【phaseKey·第N轮】角色（姓名）：内容」；max<=0 表示不截断。
func formatMessages(messages []store.Message, max int) string {
	if len(messages) == 0 {
		return "（暂无）\n"
	}
	omitted := 0
	kept := messages
	if max > 0 {
		kept, omitted = trimRecentMessages(messages, max)
	}
	var b strings.Builder
	if omitted > 0 {
		b.WriteString(fmt.Sprintf("（更早发言已省略 %d 条，仅保留最近 %d 条）\n", omitted, len(kept)))
	}
	for _, m := range kept {
		role := strings.TrimSpace(m.Role)
		if role == "" {
			role = strings.TrimSpace(m.SenderType)
		}
		name := strings.TrimSpace(m.SenderName)
		if name == "" {
			name = "系统"
		}
		content := strings.TrimSpace(m.Content)
		content = strings.ReplaceAll(content, "\n", " ")
		b.WriteString(fmt.Sprintf("【%s·第%d轮】%s（%s）：%s\n", m.PhaseKey, m.Round, role, name, content))
	}
	return b.String()
}

func formatPriorArtifacts(phases []store.MeetingPhase) string {
	var b strings.Builder
	wrote := false
	for _, ph := range phases {
		if ph.Artifact == nil {
			continue
		}
		artifact := ph.Artifact
		if strings.TrimSpace(artifact.Summary) == "" &&
			len(artifact.KeyFindings) == 0 && len(artifact.Decisions) == 0 && len(artifact.UnresolvedIssues) == 0 {
			continue
		}
		wrote = true
		phaseName := strings.TrimSpace(ph.PhaseName)
		if phaseName == "" {
			phaseName = ph.PhaseKey
		}
		b.WriteString(fmt.Sprintf("- %s（%s）：\n", phaseName, ph.PhaseKey))
		if s := strings.TrimSpace(artifact.Summary); s != "" {
			b.WriteString("  小结：")
			b.WriteString(s)
			b.WriteString("\n")
		}
		if len(artifact.KeyFindings) > 0 {
			b.WriteString("  关键发现：")
			b.WriteString(strings.Join(artifact.KeyFindings, "；"))
			b.WriteString("\n")
		}
		if len(artifact.Decisions) > 0 {
			b.WriteString("  决议：")
			b.WriteString(strings.Join(artifact.Decisions, "；"))
			b.WriteString("\n")
		}
		if len(artifact.UnresolvedIssues) > 0 {
			b.WriteString("  未决问题：")
			b.WriteString(strings.Join(artifact.UnresolvedIssues, "；"))
			b.WriteString("\n")
		}
	}
	if !wrote {
		return "（暂无）\n"
	}
	return b.String()
}

func formatUnresolvedIssues(issues []store.UnresolvedIssue) string {
	if len(issues) == 0 {
		return "（暂无）\n"
	}
	var b strings.Builder
	for _, it := range issues {
		text := strings.TrimSpace(it.Text)
		if text == "" {
			continue
		}
		status := it.Status
		if status == "" {
			status = store.UnresolvedIssueStatusOpen
		}
		b.WriteString(fmt.Sprintf("- [%s] %s（来源：%s）\n", status, text, it.PhaseKey))
	}
	if b.Len() == 0 {
		return "（暂无）\n"
	}
	return b.String()
}
