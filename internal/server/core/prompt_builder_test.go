package core

import (
	"fmt"
	"strings"
	"testing"

	"agentplatform/internal/llm"
	"agentplatform/internal/store"
)

func promptTestMeeting() store.Meeting {
	return store.Meeting{
		ID:             "m1",
		Topic:          "Q1 版本上线计划",
		Agenda:         "确认目标、排期与分工",
		Protocol:       store.ProtocolPlanning,
		ProtocolReason: "命中计划关键词",
	}
}

func promptTestPhase() store.MeetingPhase {
	return store.MeetingPhase{
		PhaseKey:     PhaseKeyPropose,
		PhaseName:    "方案与分工",
		OrderIndex:   1,
		Goal:         "提出可落地的计划方案与分工",
		Instructions: "拆解关键步骤与里程碑",
	}
}

func TestBuildSpeechPromptContainsIdentityAndContext(t *testing.T) {
	meeting := promptTestMeeting()
	phase := promptTestPhase()
	participant := store.MeetingParticipant{
		AgentID:          "agent-pm",
		Name:             "张三",
		Role:             "产品经理",
		Responsibilities: "梳理需求与优先级",
		SystemPrompt:     "你是产品经理，聚焦用户价值。",
		SpeakOrder:       0,
	}
	prior := []store.MeetingPhase{{
		PhaseKey:  PhaseKeyFrame,
		PhaseName: "目标与约束",
		Artifact: &store.PhaseArtifact{
			Summary:          "明确了目标与范围",
			KeyFindings:      []string{"关键约束是 3 月底上线"},
			Decisions:        []string{"优先保障核心流程"},
			UnresolvedIssues: []string{"上线时间待确认"},
		},
	}}
	issues := []store.UnresolvedIssue{{
		ID: "u1", Text: "上线时间待确认", PhaseKey: "frame", Status: store.UnresolvedIssueStatusOpen,
	}}
	messages := []store.Message{{
		PhaseKey: "frame", Round: 1, SenderType: store.SenderTypeAgent,
		SenderAgentID: "agent-dev", SenderName: "李四", Role: "研发负责人", Content: "技术可行。",
	}}

	req := BuildSpeechPrompt(meeting, phase, 2, participant, prior, issues, messages, 40)
	if req.Kind != llm.KindSpeech {
		t.Errorf("Kind = %q, want %q", req.Kind, llm.KindSpeech)
	}
	if req.Hints.Topic != meeting.Topic || req.Hints.PhaseKey != phase.PhaseKey ||
		req.Hints.PhaseName != phase.PhaseName || req.Hints.AgentName != participant.Name ||
		req.Hints.AgentRole != participant.Role {
		t.Errorf("hints mismatch: %+v", req.Hints)
	}
	if len(req.Messages) != 2 {
		t.Fatalf("messages len = %d, want 2", len(req.Messages))
	}
	system := req.Messages[0].Content
	for _, want := range []string{
		"张三", "产品经理", "梳理需求与优先级", "你是产品经理，聚焦用户价值。",
		"planning", "方案与分工", "propose", phase.Goal, phase.Instructions,
		"当前阶段", "300 字", "中文",
	} {
		if !strings.Contains(system, want) {
			t.Errorf("system prompt missing %q:\n%s", want, system)
		}
	}
	user := req.Messages[1].Content
	for _, want := range []string{
		"Q1 版本上线计划", "确认目标、排期与分工",
		"明确了目标与范围", "关键约束是 3 月底上线", "上线时间待确认",
		"【frame·第1轮】研发负责人（李四）：技术可行。",
		"第 2 轮",
	} {
		if !strings.Contains(user, want) {
			t.Errorf("user prompt missing %q:\n%s", want, user)
		}
	}
}

func TestBuildSpeechPromptTruncatesContextMessages(t *testing.T) {
	messages := make([]store.Message, 0, 5)
	for i := 0; i < 5; i++ {
		messages = append(messages, store.Message{
			PhaseKey: "frame", Round: 1, SenderType: store.SenderTypeAgent,
			SenderName: fmt.Sprintf("成员%d", i), Role: "角色", Content: fmt.Sprintf("发言-%d", i),
		})
	}
	req := BuildSpeechPrompt(promptTestMeeting(), promptTestPhase(), 1,
		store.MeetingParticipant{Name: "王五", Role: "测试负责人"}, nil, nil, messages, 2)
	user := req.Messages[1].Content

	if !strings.Contains(user, "更早发言已省略") {
		t.Errorf("truncated user prompt should note omission:\n%s", user)
	}
	if strings.Contains(user, "发言-0") || strings.Contains(user, "发言-2") {
		t.Errorf("older messages should be truncated:\n%s", user)
	}
	for _, want := range []string{"发言-3", "发言-4"} {
		if !strings.Contains(user, want) {
			t.Errorf("recent message %q should be kept:\n%s", want, user)
		}
	}
	if !strings.Contains(user, "（暂无）") {
		t.Errorf("empty prior artifacts/issues should show placeholder:\n%s", user)
	}
}

func TestBuildToolGuidance(t *testing.T) {
	if got := BuildToolGuidance(nil); got != "" {
		t.Errorf("BuildToolGuidance(nil) = %q, want empty", got)
	}
	if got := BuildToolGuidance([]ToolDescriptor{}); got != "" {
		t.Errorf("BuildToolGuidance(empty) = %q, want empty", got)
	}
	if got := BuildToolGuidance([]ToolDescriptor{{Name: "  ", Description: "desc"}}); got != "" {
		t.Errorf("BuildToolGuidance(blank name) = %q, want empty", got)
	}

	guidance := BuildToolGuidance([]ToolDescriptor{
		{Name: "tool_0_consult", Description: "工具：代码评审专家（技术评估）。向工具智能体咨询。"},
		{Name: "tool_1_get_status"},
	})
	for _, want := range []string{
		"tool_0_consult", "工具：代码评审专家（技术评估）。向工具智能体咨询。",
		"tool_1_get_status", "按需调用", "仅作参考", "结论", "最多",
	} {
		if !strings.Contains(guidance, want) {
			t.Errorf("guidance missing %q:\n%s", want, guidance)
		}
	}
}

func TestTrimRecentMessages(t *testing.T) {
	messages := []store.Message{{Content: "a"}, {Content: "b"}, {Content: "c"}}
	kept, omitted := trimRecentMessages(messages, 2)
	if omitted != 1 || len(kept) != 2 || kept[0].Content != "b" || kept[1].Content != "c" {
		t.Errorf("trimRecentMessages = %+v omitted=%d", kept, omitted)
	}
	kept, omitted = trimRecentMessages(messages, 10)
	if omitted != 0 || len(kept) != 3 {
		t.Errorf("no truncation expected: kept=%d omitted=%d", len(kept), omitted)
	}
	kept, omitted = trimRecentMessages(messages, 0)
	if omitted != 0 || len(kept) != 3 {
		t.Errorf("default max should keep all: kept=%d omitted=%d", len(kept), omitted)
	}
}

func TestBuildPhaseArtifactPrompt(t *testing.T) {
	meeting := promptTestMeeting()
	phase := promptTestPhase()
	msgs := []store.Message{{
		PhaseKey: phase.PhaseKey, Round: 1, SenderType: store.SenderTypeAgent,
		SenderName: "张三", Role: "产品经理", Content: "建议拆成两个里程碑。",
	}}
	prior := []store.MeetingPhase{{
		PhaseKey: PhaseKeyFrame, PhaseName: "目标与约束",
		Artifact: &store.PhaseArtifact{Summary: "目标已明确", KeyFindings: []string{"范围边界"}},
	}}
	issues := []store.UnresolvedIssue{{ID: "u1", Text: "预算待确认", PhaseKey: "frame", Status: "open"}}

	req := BuildPhaseArtifactPrompt(meeting, phase, msgs, prior, issues)
	if req.Kind != llm.KindPhaseArtifact {
		t.Errorf("Kind = %q, want %q", req.Kind, llm.KindPhaseArtifact)
	}
	if req.Hints.PhaseKey != phase.PhaseKey || req.Hints.PhaseName != phase.PhaseName || req.Hints.Topic != meeting.Topic {
		t.Errorf("hints mismatch: %+v", req.Hints)
	}
	system := req.Messages[0].Content
	for _, want := range []string{"JSON", "summary", "keyFindings", "decisions", "unresolvedIssues"} {
		if !strings.Contains(system, want) {
			t.Errorf("system prompt missing %q:\n%s", want, system)
		}
	}
	user := req.Messages[1].Content
	for _, want := range []string{
		"Q1 版本上线计划", "方案与分工", phase.Goal, phase.Instructions,
		"目标已明确", "预算待确认", "建议拆成两个里程碑。",
	} {
		if !strings.Contains(user, want) {
			t.Errorf("user prompt missing %q:\n%s", want, user)
		}
	}
}

func TestBuildSummaryPrompt(t *testing.T) {
	meeting := promptTestMeeting()
	participants := []store.MeetingParticipant{
		{AgentID: "a1", Name: "张三", Role: "产品经理", SpeakOrder: 0},
		{AgentID: "", Name: "记录员", Role: "记录员", SpeakOrder: 1},
		{AgentID: "a2", Name: "李四", Role: "研发负责人", SpeakOrder: 2},
		{AgentID: "a1", Name: "重复", Role: "重复", SpeakOrder: 3},
	}
	phases := []store.MeetingPhase{{
		PhaseKey: PhaseKeyConverge, PhaseName: "计划收敛",
		Artifact: &store.PhaseArtifact{Summary: "计划已收敛", Decisions: []string{"4 月上线"}},
	}}
	messages := []store.Message{{
		PhaseKey: "converge", Round: 1, SenderType: store.SenderTypeAgent,
		SenderName: "李四", Role: "研发负责人", Content: "研发排期确认。",
	}}
	issues := []store.UnresolvedIssue{{ID: "u1", Text: "验收标准待补充", PhaseKey: "challenge", Status: "open"}}
	checks := []string{"目标与范围明确", "关键步骤有负责人", "风险与依赖已列出"}

	req := BuildSummaryPrompt(meeting, participants, phases, messages, issues, checks)
	if req.Kind != llm.KindSummary {
		t.Errorf("Kind = %q, want %q", req.Kind, llm.KindSummary)
	}
	if req.Hints.Topic != meeting.Topic {
		t.Errorf("Hints.Topic = %q", req.Hints.Topic)
	}
	if len(req.Hints.ParticipantIDs) != 2 || req.Hints.ParticipantIDs[0] != "a1" || req.Hints.ParticipantIDs[1] != "a2" {
		t.Errorf("ParticipantIDs = %v, want [a1 a2] (non-empty deduped in order)", req.Hints.ParticipantIDs)
	}
	if len(req.Hints.CompletionCheckItems) != 3 || req.Hints.CompletionCheckItems[0] != checks[0] {
		t.Errorf("CompletionCheckItems = %v", req.Hints.CompletionCheckItems)
	}
	system := req.Messages[0].Content
	for _, want := range []string{"JSON", "summary", "keyPoints", "decisions", "unresolvedIssues", "completionCheck", "actionItems", "assigneeAgentId", "priority"} {
		if !strings.Contains(system, want) {
			t.Errorf("system prompt missing %q:\n%s", want, system)
		}
	}
	user := req.Messages[1].Content
	for _, want := range []string{
		"Q1 版本上线计划", "确认目标、排期与分工",
		"参与人列表", "张三", "李四", "agentId=a1",
		"完成检查项：目标与范围明确；关键步骤有负责人；风险与依赖已列出",
		"计划已收敛", "验收标准待补充", "【converge·第1轮】研发负责人（李四）：研发排期确认。",
	} {
		if !strings.Contains(user, want) {
			t.Errorf("user prompt missing %q:\n%s", want, user)
		}
	}
}
