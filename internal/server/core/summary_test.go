package core

import (
	"errors"
	"testing"

	"agentplatform/internal/store"
)

func TestParseSummaryBareAndFenced(t *testing.T) {
	raw := `{
		"summary": " 会议总结 ",
		"keyPoints": ["要点1", " "],
		"decisions": null,
		"unresolvedIssues": ["未决1"],
		"completionCheck": [{"item":" 目标与范围明确 ","passed":true,"note":" 已明确 "}],
		"actionItems": [
			{"title":"任务A","description":"描述A","assigneeAgentId":"a1","priority":"HIGH"},
			{"title":"","description":"","assigneeAgentId":null,"priority":"bad"}
		]
	}`
	result, err := ParseSummary(raw)
	if err != nil {
		t.Fatalf("ParseSummary error: %v", err)
	}
	if result.Summary != "会议总结" {
		t.Errorf("Summary = %q", result.Summary)
	}
	if len(result.KeyPoints) != 1 || result.KeyPoints[0] != "要点1" {
		t.Errorf("KeyPoints = %#v", result.KeyPoints)
	}
	if result.Decisions == nil || len(result.Decisions) != 0 {
		t.Errorf("Decisions should be non-nil empty: %#v", result.Decisions)
	}
	if len(result.UnresolvedIssues) != 1 || result.UnresolvedIssues[0] != "未决1" {
		t.Errorf("UnresolvedIssues = %#v", result.UnresolvedIssues)
	}
	if len(result.CompletionCheck) != 1 || result.CompletionCheck[0].Item != "目标与范围明确" || result.CompletionCheck[0].Note != "已明确" {
		t.Errorf("CompletionCheck = %+v", result.CompletionCheck)
	}
	// 空标题+空描述的待办被过滤。
	if len(result.ActionItems) != 1 || result.ActionItems[0].Title != "任务A" || result.ActionItems[0].Priority != "high" {
		t.Errorf("ActionItems = %+v", result.ActionItems)
	}

	fenced := "```json\n{\"summary\":\"总结\",\"keyPoints\":[],\"decisions\":[],\"unresolvedIssues\":[],\"completionCheck\":[],\"actionItems\":[]}\n```"
	result, err = ParseSummary(fenced)
	if err != nil {
		t.Fatalf("fenced ParseSummary error: %v", err)
	}
	if result.Summary != "总结" || result.KeyPoints == nil || result.Decisions == nil ||
		result.UnresolvedIssues == nil || result.CompletionCheck == nil || result.ActionItems == nil {
		t.Errorf("nil slices should be normalized: %+v", result)
	}
}

func TestParseSummaryErrors(t *testing.T) {
	for _, raw := range []string{"", "not json", `{}`, `{"summary":"  "}`, `{"summary":`} {
		_, err := ParseSummary(raw)
		if err == nil {
			t.Errorf("ParseSummary(%q) expected error", raw)
			continue
		}
		if !errors.Is(err, ErrRetryable) || !IsRetryableError(err) {
			t.Errorf("ParseSummary(%q) error should be retryable: %v", raw, err)
		}
	}
}

func TestNormalizeSummaryActionItems(t *testing.T) {
	valid := map[string]bool{"a1": true, "a2": true}
	items := []SummaryActionItem{
		{Title: " 任务A ", Description: " 描述 ", AssigneeAgentID: "a1", Priority: "high"},
		{Title: "", Description: "无标题", AssigneeAgentID: "ghost", Priority: "urgent"},
		{Title: "任务C", Description: "", AssigneeAgentID: "", Priority: "LOW"},
		{Title: "任务D", Description: "", AssigneeAgentID: "a2", Priority: " medium "},
	}
	got := NormalizeSummaryActionItems(items, valid)
	if len(got) != 4 {
		t.Fatalf("len = %d, want 4", len(got))
	}
	if got[0].Title != "任务A" || got[0].Description != "描述" || got[0].AssigneeAgentID != "a1" ||
		got[0].Priority != store.PriorityHigh || got[0].Status != store.ActionItemStatusPendingConfirm {
		t.Errorf("item[0] mismatch: %+v", got[0])
	}
	if got[1].Title != "待办事项" || got[1].AssigneeAgentID != "" || got[1].Priority != store.PriorityMedium {
		t.Errorf("item[1] mismatch: %+v", got[1])
	}
	if got[2].AssigneeAgentID != "" || got[2].Priority != store.PriorityLow {
		t.Errorf("item[2] mismatch: %+v", got[2])
	}
	if got[3].AssigneeAgentID != "a2" || got[3].Priority != store.PriorityMedium {
		t.Errorf("item[3] mismatch: %+v", got[3])
	}
	for i, item := range got {
		if item.Status != store.ActionItemStatusPendingConfirm {
			t.Errorf("item[%d].Status = %q, want PENDING_CONFIRM", i, item.Status)
		}
	}
}
