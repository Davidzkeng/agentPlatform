package core

import (
	"errors"
	"reflect"
	"testing"

	"agentplatform/internal/store"
)

func TestParsePhaseArtifactValid(t *testing.T) {
	raw := `{"summary":" 阶段小结 ","keyFindings":["发现1"," "],"decisions":null,"unresolvedIssues":["未决1"]}`
	artifact, err := ParsePhaseArtifact(raw)
	if err != nil {
		t.Fatalf("ParsePhaseArtifact error: %v", err)
	}
	if artifact.Summary != "阶段小结" {
		t.Errorf("Summary = %q", artifact.Summary)
	}
	if !reflect.DeepEqual(artifact.KeyFindings, []string{"发现1"}) {
		t.Errorf("KeyFindings = %#v", artifact.KeyFindings)
	}
	if artifact.Decisions == nil || len(artifact.Decisions) != 0 {
		t.Errorf("Decisions should be non-nil empty, got %#v", artifact.Decisions)
	}
	if !reflect.DeepEqual(artifact.UnresolvedIssues, []string{"未决1"}) {
		t.Errorf("UnresolvedIssues = %#v", artifact.UnresolvedIssues)
	}

	fenced := "```json\n{\"summary\":\"ok\",\"keyFindings\":[],\"decisions\":[],\"unresolvedIssues\":[]}\n```"
	artifact, err = ParsePhaseArtifact(fenced)
	if err != nil {
		t.Fatalf("fenced ParsePhaseArtifact error: %v", err)
	}
	if artifact.Summary != "ok" {
		t.Errorf("fenced summary = %q", artifact.Summary)
	}
}

func TestParsePhaseArtifactErrorsAreRetryable(t *testing.T) {
	cases := []string{
		"",
		"not json",
		`{}`,
		`{"summary":"   "}`,
		`{"summary":`,
	}
	for _, raw := range cases {
		_, err := ParsePhaseArtifact(raw)
		if err == nil {
			t.Errorf("ParsePhaseArtifact(%q) expected error", raw)
			continue
		}
		if !errors.Is(err, ErrRetryable) || !IsRetryableError(err) {
			t.Errorf("ParsePhaseArtifact(%q) error should be retryable: %v", raw, err)
		}
	}
}

func TestMergeUnresolvedIssuesDedupAndAppend(t *testing.T) {
	existing := []store.UnresolvedIssue{
		{ID: "old-1", Text: " 上线时间待确认 ", PhaseKey: "frame", Status: store.UnresolvedIssueStatusOpen},
	}
	merged := MergeUnresolvedIssues(existing, []string{"上线时间待确认", "  ", "风险依赖未确认", "风险依赖未确认"}, "challenge")
	if len(merged) != 2 {
		t.Fatalf("merged len = %d, want 2: %+v", len(merged), merged)
	}
	if merged[0].ID != "old-1" || merged[0].Text != "上线时间待确认" || merged[0].PhaseKey != "frame" {
		t.Errorf("existing issue should be preserved: %+v", merged[0])
	}
	second := merged[1]
	if second.ID == "" || second.Text != "风险依赖未确认" || second.PhaseKey != "challenge" || second.Status != store.UnresolvedIssueStatusOpen {
		t.Errorf("new issue mismatch: %+v", second)
	}

	// 输入文本再次合并应去重。
	again := MergeUnresolvedIssues(merged, []string{"风险依赖未确认"}, "converge")
	if len(again) != 2 {
		t.Errorf("re-merge len = %d, want 2", len(again))
	}

	empty := MergeUnresolvedIssues(nil, nil, "frame")
	if empty == nil || len(empty) != 0 {
		t.Errorf("MergeUnresolvedIssues should return non-nil empty slice, got %#v", empty)
	}
}

func TestNormalizeCompletionCheck(t *testing.T) {
	template := []string{"目标与范围明确", "关键步骤有负责人", "风险与依赖已列出"}
	evaluated := []store.CompletionCheckItem{
		{Item: " 未评估", Passed: true, Note: "template item should be ignored"},
		{Item: "风险与依赖已列出", Passed: true, Note: " 已列出 "},
		{Item: "关键步骤有负责人", Passed: false, Note: ""},
	}
	got := NormalizeCompletionCheck(template, evaluated)
	if len(got) != 3 {
		t.Fatalf("len = %d, want 3: %+v", len(got), got)
	}
	if got[0].Item != template[0] || got[0].Passed || got[0].Note != "未评估" {
		t.Errorf("item[0] mismatch: %+v", got[0])
	}
	if got[1].Item != template[1] || got[1].Passed || got[1].Note != "" {
		t.Errorf("item[1] mismatch: %+v", got[1])
	}
	if got[2].Item != template[2] || !got[2].Passed || got[2].Note != "已列出" {
		t.Errorf("item[2] mismatch: %+v", got[2])
	}

	empty := NormalizeCompletionCheck(nil, evaluated)
	if empty == nil || len(empty) != 0 {
		t.Errorf("empty template should return non-nil empty slice: %#v", empty)
	}
}
