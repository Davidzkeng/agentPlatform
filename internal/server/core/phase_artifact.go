package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"agentplatform/internal/store"
)

// ParsePhaseArtifact 解析阶段产物 JSON（支持裸 JSON 或 ```json 代码块），
// 并做字段校验与归一化（nil 切片转为空数组）。错误均为可重试错误。
func ParsePhaseArtifact(text string) (store.PhaseArtifact, error) {
	raw := strings.TrimSpace(extractJSONObject(text))
	if raw == "" {
		return store.PhaseArtifact{}, newRetryableError("阶段产物为空")
	}

	var artifact store.PhaseArtifact
	if err := json.Unmarshal([]byte(raw), &artifact); err != nil {
		return store.PhaseArtifact{}, newRetryableError("阶段产物 JSON 解析失败: %v", err)
	}

	artifact.Summary = strings.TrimSpace(artifact.Summary)
	if artifact.Summary == "" {
		return store.PhaseArtifact{}, newRetryableError("阶段产物缺少 summary")
	}
	artifact.KeyFindings = normalizeStringSlice(artifact.KeyFindings)
	artifact.Decisions = normalizeStringSlice(artifact.Decisions)
	artifact.UnresolvedIssues = normalizeStringSlice(artifact.UnresolvedIssues)
	artifact.Error = strings.TrimSpace(artifact.Error)
	return artifact, nil
}

// MergeUnresolvedIssues 按 TrimSpace 后的文本去重合并未决问题：
// 保留已有项，新项生成 uuid ID 且 status=open、phaseKey 为传入阶段键。
func MergeUnresolvedIssues(existing []store.UnresolvedIssue, newTexts []string, phaseKey string) []store.UnresolvedIssue {
	result := make([]store.UnresolvedIssue, 0, len(existing)+len(newTexts))
	seen := make(map[string]bool, len(existing)+len(newTexts))
	for _, it := range existing {
		text := strings.TrimSpace(it.Text)
		if text == "" {
			continue
		}
		it.Text = text
		if it.Status == "" {
			it.Status = store.UnresolvedIssueStatusOpen
		}
		if seen[text] {
			continue
		}
		seen[text] = true
		result = append(result, it)
	}
	for _, raw := range newTexts {
		text := strings.TrimSpace(raw)
		if text == "" || seen[text] {
			continue
		}
		seen[text] = true
		result = append(result, store.UnresolvedIssue{
			ID:       uuid.NewString(),
			Text:     text,
			PhaseKey: phaseKey,
			Status:   store.UnresolvedIssueStatusOpen,
		})
	}
	return result
}

// NormalizeCompletionCheck 按协议模板顺序逐项匹配评估结果：
// 模板项缺失时补 {Item, Passed:false, Note:"未评估"}；只保留模板中的项。
func NormalizeCompletionCheck(template []string, evaluated []store.CompletionCheckItem) []store.CompletionCheckItem {
	result := make([]store.CompletionCheckItem, 0, len(template))
	for _, rawItem := range template {
		item := strings.TrimSpace(rawItem)
		if item == "" {
			continue
		}
		matched := false
		for _, ev := range evaluated {
			if strings.TrimSpace(ev.Item) != item {
				continue
			}
			result = append(result, store.CompletionCheckItem{
				Item:   item,
				Passed: ev.Passed,
				Note:   strings.TrimSpace(ev.Note),
			})
			matched = true
			break
		}
		if !matched {
			result = append(result, store.CompletionCheckItem{
				Item:   item,
				Passed: false,
				Note:   "未评估",
			})
		}
	}
	return result
}

// normalizeStringSlice 去除首尾空白、丢弃空项，并保证返回非 nil 切片。
func normalizeStringSlice(items []string) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		if s := strings.TrimSpace(item); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// retryableError 表示可直接重试的解析/校验错误。
type retryableError struct {
	message string
}

func (e *retryableError) Error() string { return e.message }

func (e *retryableError) Unwrap() error { return ErrRetryable }

// ErrRetryable 用于判断错误是否可重试。
var ErrRetryable = errors.New("可重试错误")

func newRetryableError(format string, args ...any) error {
	return &retryableError{message: fmt.Sprintf(format, args...)}
}

// IsRetryableError 判断错误是否为可重试错误。
func IsRetryableError(err error) bool {
	return errors.Is(err, ErrRetryable)
}
