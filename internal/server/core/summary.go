package core

import (
	"encoding/json"
	"strings"

	"agentplatform/internal/store"
)

// SummaryActionItem 是最终总结 JSON 中的一条待办（负责人可为 null/空）。
type SummaryActionItem struct {
	Title           string `json:"title"`
	Description     string `json:"description"`
	AssigneeAgentID string `json:"assigneeAgentId"`
	Priority        string `json:"priority"`
}

// SummaryResult 是解析后的最终总结结构。
type SummaryResult struct {
	Summary          string                      `json:"summary"`
	KeyPoints        []string                    `json:"keyPoints"`
	Decisions        []string                    `json:"decisions"`
	UnresolvedIssues []string                    `json:"unresolvedIssues"`
	CompletionCheck  []store.CompletionCheckItem `json:"completionCheck"`
	ActionItems      []SummaryActionItem         `json:"actionItems"`
}

// ParseSummary 解析最终总结 JSON（支持裸 JSON 或 ```json 代码块），
// 校验 summary 非空并归一化数组字段（nil → []）。错误均为可重试错误。
func ParseSummary(text string) (SummaryResult, error) {
	raw := strings.TrimSpace(extractJSONObject(text))
	if raw == "" {
		return SummaryResult{}, newRetryableError("总结内容为空")
	}

	var result SummaryResult
	if err := json.Unmarshal([]byte(raw), &result); err != nil {
		return SummaryResult{}, newRetryableError("总结 JSON 解析失败: %v", err)
	}
	result.Summary = strings.TrimSpace(result.Summary)
	if result.Summary == "" {
		return SummaryResult{}, newRetryableError("总结缺少 summary")
	}
	result.KeyPoints = normalizeStringSlice(result.KeyPoints)
	result.Decisions = normalizeStringSlice(result.Decisions)
	result.UnresolvedIssues = normalizeStringSlice(result.UnresolvedIssues)

	if result.CompletionCheck == nil {
		result.CompletionCheck = []store.CompletionCheckItem{}
	} else {
		normalized := make([]store.CompletionCheckItem, 0, len(result.CompletionCheck))
		for _, item := range result.CompletionCheck {
			item.Item = strings.TrimSpace(item.Item)
			item.Note = strings.TrimSpace(item.Note)
			if item.Item == "" {
				continue
			}
			normalized = append(normalized, item)
		}
		result.CompletionCheck = normalized
	}

	if result.ActionItems == nil {
		result.ActionItems = []SummaryActionItem{}
	} else {
		normalized := make([]SummaryActionItem, 0, len(result.ActionItems))
		for _, item := range result.ActionItems {
			item.Title = strings.TrimSpace(item.Title)
			item.Description = strings.TrimSpace(item.Description)
			item.AssigneeAgentID = strings.TrimSpace(item.AssigneeAgentID)
			item.Priority = strings.ToLower(strings.TrimSpace(item.Priority))
			if item.Title == "" && item.Description == "" {
				continue
			}
			normalized = append(normalized, item)
		}
		result.ActionItems = normalized
	}
	return result, nil
}

// NormalizeSummaryActionItems 将总结中的待办归一化为 store.ActionItem：
// 空标题补「待办事项」；负责人不在 validAgentIDs 时置空；优先级非法归为 medium；状态 PENDING_CONFIRM。
func NormalizeSummaryActionItems(items []SummaryActionItem, validAgentIDs map[string]bool) []store.ActionItem {
	result := make([]store.ActionItem, 0, len(items))
	for _, item := range items {
		title := strings.TrimSpace(item.Title)
		if title == "" {
			title = "待办事项"
		}
		assignee := strings.TrimSpace(item.AssigneeAgentID)
		if assignee == "" || !validAgentIDs[assignee] {
			assignee = ""
		}
		priority := strings.ToLower(strings.TrimSpace(item.Priority))
		switch priority {
		case store.PriorityHigh, store.PriorityMedium, store.PriorityLow:
		default:
			priority = store.PriorityMedium
		}
		result = append(result, store.ActionItem{
			Title:           title,
			Description:     strings.TrimSpace(item.Description),
			AssigneeAgentID: assignee,
			Priority:        priority,
			Status:          store.ActionItemStatusPendingConfirm,
		})
	}
	return result
}
