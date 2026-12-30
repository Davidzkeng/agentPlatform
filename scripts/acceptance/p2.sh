#!/usr/bin/env bash
# P2 LLM 客户端与 Mock 独立验收脚本（QA 维护）
# 覆盖：go build ./... / internal/llm 单测（含 httptest SSE）/ go test ./... 回归
#       + 临时 Go 程序独立验证 MockClient（route/roles/phase_artifact/summary/speech）与 llm.New 工厂选择
# 用法：在任意目录执行 /path/to/scripts/acceptance/p2.sh
# 约束：非交互、无外部网络、不读取 .env、不启动常驻进程、不修改现有源码/测试，结束清理临时文件
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "$SCRIPT_DIR/../.." && pwd)"
cd "$ROOT_DIR"

TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/agentplatform-p2.XXXXXX")"
LOG_DIR="$TMP_DIR/logs"
mkdir -p "$LOG_DIR"

# 独立行为验证的临时 Go 程序需位于模块根内（internal 包导入约束），脚本结束时 trap 清理
VERIFY_DIR=""

PASS_COUNT=0
FAIL_COUNT=0
RESULT_LINES=()

section() { printf '\n===== %s =====\n' "$1"; }
info() { printf '[INFO] %s\n' "$1"; }

record_pass() {
  PASS_COUNT=$((PASS_COUNT + 1))
  RESULT_LINES+=("PASS  $1")
  printf '[PASS] %s\n' "$1"
}

record_fail() {
  FAIL_COUNT=$((FAIL_COUNT + 1))
  RESULT_LINES+=("FAIL  $1")
  printf '[FAIL] %s\n' "$1" >&2
}

dump_log() {
  local file="$1" lines="${2:-25}"
  if [ -f "$file" ]; then
    printf -- '------ %s (last %s lines) ------\n' "$file" "$lines" >&2
    tail -n "$lines" "$file" >&2 || true
    printf -- '------ end ------\n' >&2
  fi
}

cleanup() {
  local rc=$?
  if [ -n "${VERIFY_DIR:-}" ] && [ -d "$VERIFY_DIR" ]; then
    rm -rf "$VERIFY_DIR" 2>/dev/null || true
  fi
  rm -rf "$TMP_DIR" 2>/dev/null || true
  exit "$rc"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

# =====================================================================
# 阶段 1：静态检查与单元测试
# =====================================================================
section "阶段 1：静态检查与单元测试"
info "项目根目录: $ROOT_DIR"
info "临时目录: $TMP_DIR"

info "执行 go build ./..."
if (cd "$ROOT_DIR" && go build ./... >"$LOG_DIR/go-build.log" 2>&1); then
  record_pass "go build ./... 通过"
else
  record_fail "go build ./... 失败"
  dump_log "$LOG_DIR/go-build.log" 30
fi

info "执行 go test -count=1 -v ./internal/llm/..."
if (cd "$ROOT_DIR" && go test -count=1 -v ./internal/llm/... >"$LOG_DIR/go-test-llm.log" 2>&1); then
  record_pass "go test -count=1 ./internal/llm/... 通过（含 Mock、factory 与 httptest SSE 单测）"
  SSE_TESTS=(
    TestOpenAIClientChatStream
    TestOpenAIClientChatStreamOnDeltaError
    TestOpenAIClientChatStreamNon200
    TestOpenAIClientChatStreamContextCancel
    TestOpenAIClientTimeout
  )
  MISSING_SSE=()
  for t in "${SSE_TESTS[@]}"; do
    if ! grep -q -- "--- PASS: ${t} " "$LOG_DIR/go-test-llm.log"; then
      MISSING_SSE+=("$t")
    fi
  done
  if [ "${#MISSING_SSE[@]}" -eq 0 ]; then
    record_pass "OpenAI 客户端 SSE 增量解析/[DONE]/onDelta 错误/context 取消/超时由 internal/llm httptest 单测覆盖并通过（${SSE_TESTS[*]}）"
  else
    record_fail "internal/llm 单测中未发现预期 SSE httptest 用例通过: ${MISSING_SSE[*]}"
  fi
else
  record_fail "go test -count=1 ./internal/llm/... 失败"
  dump_log "$LOG_DIR/go-test-llm.log" 60
fi

info "执行 go test -count=1 ./...（回归）"
if (cd "$ROOT_DIR" && go test -count=1 ./... >"$LOG_DIR/go-test-all.log" 2>&1); then
  record_pass "go test -count=1 ./... 通过（回归）"
else
  record_fail "go test -count=1 ./... 失败（回归）"
  dump_log "$LOG_DIR/go-test-all.log" 50
fi

# =====================================================================
# 阶段 2：Mock 与工厂独立行为验证（临时 Go 程序，不修改现有源码/测试）
# =====================================================================
section "阶段 2：Mock 与工厂独立行为验证（临时 Go 程序）"
VERIFY_DIR="$(mktemp -d "$ROOT_DIR/p2verify.XXXXXX")"
info "生成临时验证程序: $VERIFY_DIR/main.go（结束后删除）"

cat >"$VERIFY_DIR/main.go" <<'GO'
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"agentplatform/internal/config"
	"agentplatform/internal/llm"
)

var failures int

func pass(format string, args ...any) {
	fmt.Printf("PASS\t%s\n", fmt.Sprintf(format, args...))
}

func fail(format string, args ...any) {
	failures++
	fmt.Printf("FAIL\t%s\n", fmt.Sprintf(format, args...))
}

func sample(format string, args ...any) {
	fmt.Printf("SAMPLE\t%s\n", fmt.Sprintf(format, args...))
}

func validJSONObject(out string) (map[string]json.RawMessage, error) {
	if !json.Valid([]byte(out)) {
		return nil, fmt.Errorf("输出不是合法 JSON: %s", out)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(out), &obj); err != nil {
		return nil, fmt.Errorf("输出不是 JSON 对象: %v", err)
	}
	return obj, nil
}

func requireKeys(obj map[string]json.RawMessage, keys ...string) []string {
	var missing []string
	for _, k := range keys {
		if _, ok := obj[k]; !ok {
			missing = append(missing, k)
		}
	}
	return missing
}

func checkRoute(ctx context.Context, c *llm.MockClient) {
	cases := []struct {
		topic   string
		want    string
		showIt  bool
		comment string
	}{
		{"Q1 版本上线计划", "planning", true, "planning/计划"},
		{"双十一活动排期", "planning", false, "planning/排期"},
		{"重构项目里程碑评审", "planning", false, "planning/里程碑"},
		{"线上支付服务故障复盘", "problem_solving", true, "problem_solving/故障"},
		{"发布后接口报错分析", "problem_solving", false, "problem_solving/报错"},
		{"定位内存泄漏根因", "problem_solving", false, "problem_solving/根因"},
		{"数据库连接超时排查", "problem_solving", false, "problem_solving/排查"},
		{"上线前配置验证", "verification", true, "verification/验证"},
		{"权限规则评审", "verification", false, "verification/规则"},
		{"关键主张的证据核对", "verification", false, "verification/证据"},
		{"多端数据一致性核查", "verification", false, "verification/一致性"},
		{"安全合规检查", "verification", false, "verification/检查"},
		{"消息队列选型", "decision_selection", true, "decision_selection/选型"},
		{"两套方案对比", "decision_selection", false, "decision_selection/对比"},
		{"最终技术路线选择", "decision_selection", false, "decision_selection/选择"},
		{"预算分配决策", "decision_selection", false, "decision_selection/决策"},
		{"团队周会", "problem_solving", true, "默认兜底"},
	}

	var errs []string
	for _, tc := range cases {
		out, err := c.Chat(ctx, llm.ChatRequest{
			Kind:  llm.KindRoute,
			Hints: llm.RequestHints{Topic: tc.topic},
		})
		if err != nil {
			errs = append(errs, fmt.Sprintf("[%s] 调用失败: %v", tc.comment, err))
			continue
		}
		obj, err := validJSONObject(out)
		if err != nil {
			errs = append(errs, fmt.Sprintf("[%s] %v", tc.comment, err))
			continue
		}
		if missing := requireKeys(obj, "protocol", "reason"); len(missing) > 0 {
			errs = append(errs, fmt.Sprintf("[%s] 缺少字段 %v", tc.comment, missing))
			continue
		}
		var resp struct {
			Protocol string `json:"protocol"`
			Reason   string `json:"reason"`
		}
		if err := json.Unmarshal([]byte(out), &resp); err != nil {
			errs = append(errs, fmt.Sprintf("[%s] 解析失败: %v", tc.comment, err))
			continue
		}
		if resp.Protocol != tc.want {
			errs = append(errs, fmt.Sprintf("[%s] protocol=%q，期望 %q", tc.comment, resp.Protocol, tc.want))
		}
		if strings.TrimSpace(resp.Reason) == "" {
			errs = append(errs, fmt.Sprintf("[%s] reason 为空", tc.comment))
		}
		if tc.showIt {
			sample("route [%s] 议题「%s」 -> %s | 理由: %s", tc.comment, tc.topic, resp.Protocol, resp.Reason)
		}
	}
	if len(errs) > 0 {
		fail("MockClient Kind=route 校验失败：%s", strings.Join(errs, "；"))
		return
	}
	pass("MockClient Kind=route：4 类关键词（planning/problem_solving/verification/decision_selection）与默认 problem_solving 共 %d 组输入均输出合法 JSON 且 protocol 正确并附理由", len(cases))
}

type mockRole struct {
	Name             string `json:"name"`
	Role             string `json:"role"`
	Responsibilities string `json:"responsibilities"`
	SystemPrompt     string `json:"systemPrompt"`
}

func checkRoles(ctx context.Context, c *llm.MockClient) {
	checkOne := func(label string, hints llm.RequestHints, wantCount int, showSample bool) []string {
		out, err := c.Chat(ctx, llm.ChatRequest{Kind: llm.KindRoles, Hints: hints})
		if err != nil {
			return []string{fmt.Sprintf("%s 调用失败: %v", label, err)}
		}
		obj, err := validJSONObject(out)
		if err != nil {
			return []string{fmt.Sprintf("%s %v", label, err)}
		}
		if missing := requireKeys(obj, "roles"); len(missing) > 0 {
			return []string{fmt.Sprintf("%s 缺少字段 %v", label, missing)}
		}
		var resp struct {
			Roles []mockRole `json:"roles"`
		}
		if err := json.Unmarshal([]byte(out), &resp); err != nil {
			return []string{fmt.Sprintf("%s 解析失败: %v", label, err)}
		}
		var errs []string
		if len(resp.Roles) != wantCount {
			errs = append(errs, fmt.Sprintf("%s roles 长度=%d，期望 %d", label, len(resp.Roles), wantCount))
		}
		names := make([]string, 0, len(resp.Roles))
		for i, r := range resp.Roles {
			if strings.TrimSpace(r.Name) == "" || strings.TrimSpace(r.Role) == "" ||
				strings.TrimSpace(r.Responsibilities) == "" || strings.TrimSpace(r.SystemPrompt) == "" {
				errs = append(errs, fmt.Sprintf("%s roles[%d] 字段不完整: %+v", label, i, r))
			}
			names = append(names, r.Name)
		}
		if showSample && len(errs) == 0 {
			sample("roles [%s] 数量=%d，角色=%s", label, len(resp.Roles), strings.Join(names, "/"))
		}
		return errs
	}

	var mainErrs []string
	mainErrs = append(mainErrs, checkOne("RoleCount=4", llm.RequestHints{RoleCount: 4, Topic: "Q1 版本上线计划"}, 4, true)...)
	if len(mainErrs) > 0 {
		fail("MockClient Kind=roles 校验失败：%s", strings.Join(mainErrs, "；"))
	} else {
		pass("MockClient Kind=roles：RoleCount=4 输出合法 JSON，roles 长度 4，各角色 name/role/responsibilities/systemPrompt 字段齐全非空")
	}

	boundaries := []struct {
		label string
		hints llm.RequestHints
		want  int
	}{
		{"RoleCount=2", llm.RequestHints{RoleCount: 2}, 2},
		{"RoleCount=8", llm.RequestHints{RoleCount: 8}, 8},
		{"RoleCount=1(下限 clamp)", llm.RequestHints{RoleCount: 1}, 2},
		{"RoleCount=99(上限 clamp)", llm.RequestHints{RoleCount: 99}, 8},
		{"未指定(默认)", llm.RequestHints{}, 4},
	}
	var boundErrs []string
	for _, b := range boundaries {
		boundErrs = append(boundErrs, checkOne(b.label, b.hints, b.want, false)...)
	}
	if len(boundErrs) > 0 {
		fail("MockClient Kind=roles 边界计数校验失败：%s", strings.Join(boundErrs, "；"))
	} else {
		pass("MockClient Kind=roles 边界计数：2→2、8→8、1→2（下限 clamp）、99→8（上限 clamp）、默认→4 均输出合法 JSON 且数量合理")
	}
}

func checkPhaseArtifact(ctx context.Context, c *llm.MockClient) {
	phases := []string{"frame", "propose", "challenge", "converge"}
	var errs []string
	for _, phaseKey := range phases {
		out, err := c.Chat(ctx, llm.ChatRequest{
			Kind: llm.KindPhaseArtifact,
			Hints: llm.RequestHints{
				Topic:     "Q1 版本上线计划",
				PhaseKey:  phaseKey,
				AgentRole: "记录员",
			},
			Messages: []llm.Message{{Role: "user", Content: "请整理本阶段产物"}},
		})
		if err != nil {
			errs = append(errs, fmt.Sprintf("[%s] 调用失败: %v", phaseKey, err))
			continue
		}
		obj, err := validJSONObject(out)
		if err != nil {
			errs = append(errs, fmt.Sprintf("[%s] %v", phaseKey, err))
			continue
		}
		if missing := requireKeys(obj, "summary", "keyFindings", "decisions", "unresolvedIssues"); len(missing) > 0 {
			errs = append(errs, fmt.Sprintf("[%s] 缺少字段 %v", phaseKey, missing))
			continue
		}
		var resp struct {
			Summary          string   `json:"summary"`
			KeyFindings      []string `json:"keyFindings"`
			Decisions        []string `json:"decisions"`
			UnresolvedIssues []string `json:"unresolvedIssues"`
		}
		if err := json.Unmarshal([]byte(out), &resp); err != nil {
			errs = append(errs, fmt.Sprintf("[%s] 解析失败: %v", phaseKey, err))
			continue
		}
		if strings.TrimSpace(resp.Summary) == "" {
			errs = append(errs, fmt.Sprintf("[%s] summary 为空", phaseKey))
		}
		if len(resp.KeyFindings) == 0 {
			errs = append(errs, fmt.Sprintf("[%s] keyFindings 为空", phaseKey))
		}
		if len(resp.Decisions) == 0 {
			errs = append(errs, fmt.Sprintf("[%s] decisions 为空", phaseKey))
		}
		if resp.UnresolvedIssues == nil {
			errs = append(errs, fmt.Sprintf("[%s] unresolvedIssues 为 null，期望数组", phaseKey))
			continue
		}
		if phaseKey == "challenge" {
			if len(resp.UnresolvedIssues) == 0 {
				errs = append(errs, fmt.Sprintf("[%s] unresolvedIssues 为空，期望非空", phaseKey))
			}
			sample("phase_artifact [challenge]: %s", out)
		} else {
			raw := strings.TrimSpace(string(obj["unresolvedIssues"]))
			if raw != "[]" {
				errs = append(errs, fmt.Sprintf("[%s] unresolvedIssues=%s，期望空数组 []", phaseKey, raw))
			}
		}
	}
	if len(errs) > 0 {
		fail("MockClient Kind=phase_artifact 校验失败：%s", strings.Join(errs, "；"))
		return
	}
	pass("MockClient Kind=phase_artifact：frame/propose/challenge/converge 均输出合法 JSON 且 summary/keyFindings/decisions/unresolvedIssues 齐全；challenge 的 unresolvedIssues 非空，其他阶段为空数组 []")
}

type mockCompletionCheck struct {
	Item   string `json:"item"`
	Passed bool   `json:"passed"`
	Note   string `json:"note"`
}

type mockActionItem struct {
	Title           string  `json:"title"`
	Description     string  `json:"description"`
	AssigneeAgentID *string `json:"assigneeAgentId"`
	Priority        string  `json:"priority"`
}

func checkSummary(ctx context.Context, c *llm.MockClient) {
	checkItems := []string{"目标与范围明确", "关键步骤有负责人", "风险与依赖已列出"}
	participants := []string{"agent-1", "agent-2"}
	out, err := c.Chat(ctx, llm.ChatRequest{
		Kind: llm.KindSummary,
		Hints: llm.RequestHints{
			Topic:                "Q1 版本上线计划",
			ParticipantIDs:       participants,
			CompletionCheckItems: checkItems,
		},
		Messages: []llm.Message{{Role: "user", Content: "请输出最终总结"}},
	})
	if err != nil {
		fail("MockClient Kind=summary 调用失败: %v", err)
		return
	}
	obj, err := validJSONObject(out)
	if err != nil {
		fail("MockClient Kind=summary 校验失败：%v", err)
		return
	}

	var errs []string
	if missing := requireKeys(obj, "summary", "keyPoints", "decisions", "unresolvedIssues", "completionCheck", "actionItems"); len(missing) > 0 {
		errs = append(errs, fmt.Sprintf("缺少顶层字段 %v", missing))
	}

	var resp struct {
		Summary          string                `json:"summary"`
		KeyPoints        []string              `json:"keyPoints"`
		Decisions        []string              `json:"decisions"`
		UnresolvedIssues []string              `json:"unresolvedIssues"`
		CompletionCheck  []mockCompletionCheck `json:"completionCheck"`
		ActionItems      []mockActionItem      `json:"actionItems"`
	}
	if err := json.Unmarshal([]byte(out), &resp); err != nil {
		fail("MockClient Kind=summary 解析失败: %v（输出: %s）", err, out)
		return
	}

	if strings.TrimSpace(resp.Summary) == "" {
		errs = append(errs, "summary 为空")
	}
	if len(resp.KeyPoints) != 3 {
		errs = append(errs, fmt.Sprintf("keyPoints 数量=%d，期望 3", len(resp.KeyPoints)))
	}
	if len(resp.Decisions) != 2 {
		errs = append(errs, fmt.Sprintf("decisions 数量=%d，期望 2", len(resp.Decisions)))
	}
	if len(resp.UnresolvedIssues) != 1 {
		errs = append(errs, fmt.Sprintf("unresolvedIssues 数量=%d，期望 1", len(resp.UnresolvedIssues)))
	}

	if len(resp.CompletionCheck) != len(checkItems) {
		errs = append(errs, fmt.Sprintf("completionCheck 数量=%d，期望 %d（与传入检查项一致）", len(resp.CompletionCheck), len(checkItems)))
	} else {
		var rawChecks []map[string]json.RawMessage
		if raw, ok := obj["completionCheck"]; ok {
			if err := json.Unmarshal(raw, &rawChecks); err != nil {
				errs = append(errs, fmt.Sprintf("completionCheck 不是对象数组: %v", err))
			} else {
				for i, item := range rawChecks {
					if missing := requireKeys(item, "item", "passed", "note"); len(missing) > 0 {
						errs = append(errs, fmt.Sprintf("completionCheck[%d] 缺少字段 %v", i, missing))
					}
				}
			}
		}
		for i, cc := range resp.CompletionCheck {
			if cc.Item != checkItems[i] {
				errs = append(errs, fmt.Sprintf("completionCheck[%d].item=%q，期望 %q", i, cc.Item, checkItems[i]))
			}
			if !cc.Passed {
				errs = append(errs, fmt.Sprintf("completionCheck[%d].passed=false，期望 true", i))
			}
			if strings.TrimSpace(cc.Note) == "" {
				errs = append(errs, fmt.Sprintf("completionCheck[%d].note 为空", i))
			}
		}
	}

	if len(resp.ActionItems) != 3 {
		errs = append(errs, fmt.Sprintf("actionItems 数量=%d，期望 3", len(resp.ActionItems)))
	} else {
		var rawItems []map[string]json.RawMessage
		if raw, ok := obj["actionItems"]; ok {
			if err := json.Unmarshal(raw, &rawItems); err != nil {
				errs = append(errs, fmt.Sprintf("actionItems 不是对象数组: %v", err))
			} else {
				for i, item := range rawItems {
					if missing := requireKeys(item, "title", "description", "assigneeAgentId", "priority"); len(missing) > 0 {
						errs = append(errs, fmt.Sprintf("actionItems[%d] 缺少字段 %v", i, missing))
					}
				}
			}
		}
		wantAssignees := []string{"agent-1", "agent-2", "agent-1"}
		validPriority := map[string]bool{"high": true, "medium": true, "low": true}
		for i, item := range resp.ActionItems {
			if strings.TrimSpace(item.Title) == "" || strings.TrimSpace(item.Description) == "" {
				errs = append(errs, fmt.Sprintf("actionItems[%d] title/description 为空", i))
			}
			if item.AssigneeAgentID == nil {
				errs = append(errs, fmt.Sprintf("actionItems[%d].assigneeAgentId=null，期望 %q（按 ParticipantIDs 轮询）", i, wantAssignees[i]))
			} else if *item.AssigneeAgentID != wantAssignees[i] {
				errs = append(errs, fmt.Sprintf("actionItems[%d].assigneeAgentId=%q，期望 %q（按 ParticipantIDs 轮询）", i, *item.AssigneeAgentID, wantAssignees[i]))
			}
			if !validPriority[item.Priority] {
				errs = append(errs, fmt.Sprintf("actionItems[%d].priority=%q 非法（期望 high/medium/low）", i, item.Priority))
			}
		}
	}

	if len(errs) > 0 {
		fail("MockClient Kind=summary 校验失败：%s", strings.Join(errs, "；"))
		return
	}
	sample("summary: %s", out)
	pass("MockClient Kind=summary：输出合法 JSON，keyPoints=3、decisions=2、unresolvedIssues=1、actionItems=3 且 assigneeAgentId 按 ParticipantIDs 轮询（agent-1/agent-2/agent-1）、completionCheck 对传入 3 项检查全部 passed=true")
}

func checkSpeechStream(ctx context.Context, c *llm.MockClient) {
	req := llm.ChatRequest{
		Kind: llm.KindSpeech,
		Hints: llm.RequestHints{
			Topic:     "Q1 版本上线计划",
			PhaseKey:  "propose",
			PhaseName: "方案与分工",
			AgentName: "产品经理",
			AgentRole: "产品经理",
		},
		Messages: []llm.Message{{Role: "user", Content: "请就方案与分工发言"}},
	}
	full, err := c.Chat(ctx, req)
	if err != nil {
		fail("MockClient Kind=speech Chat 调用失败: %v", err)
		return
	}
	var deltas []string
	streamed, err := c.ChatStream(ctx, req, func(delta string) error {
		deltas = append(deltas, delta)
		return nil
	})
	if err != nil {
		fail("MockClient Kind=speech ChatStream 调用失败: %v", err)
		return
	}
	joined := strings.Join(deltas, "")
	var errs []string
	if strings.TrimSpace(full) == "" {
		errs = append(errs, "Chat 返回内容为空")
	}
	if streamed != full {
		errs = append(errs, "ChatStream 返回值与 Chat 不一致")
	}
	if joined != full {
		errs = append(errs, "ChatStream delta 拼接结果与 Chat 返回不一致")
	}
	if len(deltas) <= 1 {
		errs = append(errs, fmt.Sprintf("delta 分片数=%d，期望多片流式输出", len(deltas)))
	}
	if len(errs) > 0 {
		fail("MockClient Kind=speech ChatStream 校验失败：%s", strings.Join(errs, "；"))
		return
	}
	sample("speech stream: 文本长度=%d 字符，delta 分片数=%d，delta 拼接与 Chat 返回一致", len([]rune(full)), len(deltas))
	pass("MockClient Kind=speech：ChatStream 的 delta 拼接结果与 Chat 返回一致且非空（%d 字符 / %d 个分片）", len([]rune(full)), len(deltas))
}

func checkFactory() {
	// LLM_MODE=mock 强制 Mock（即便提供了 key）
	var mockErrs []string
	for _, cfg := range []config.Config{
		{LLMMode: "mock"},
		{LLMMode: "mock", LLMAPIKey: "sk-should-be-ignored"},
	} {
		c, err := llm.New(cfg)
		if err != nil {
			mockErrs = append(mockErrs, fmt.Sprintf("cfg=%+v 返回错误: %v", cfg, err))
			continue
		}
		if _, ok := c.(*llm.MockClient); !ok {
			mockErrs = append(mockErrs, fmt.Sprintf("cfg=%+v 返回类型 %T，期望 *llm.MockClient", cfg, c))
		}
	}
	if len(mockErrs) > 0 {
		fail("llm.New 工厂 LLM_MODE=mock 校验失败：%s", strings.Join(mockErrs, "；"))
	} else {
		pass("llm.New 工厂：LLM_MODE=mock 返回 *MockClient（强制 Mock，忽略 key）")
	}

	// auto 无 key -> Mock
	c, err := llm.New(config.Config{LLMMode: "auto"})
	if err != nil {
		fail("llm.New 工厂：LLM_MODE=auto 无 key 返回错误: %v", err)
	} else if _, ok := c.(*llm.MockClient); !ok {
		fail("llm.New 工厂：LLM_MODE=auto 无 key 返回类型 %T，期望 *llm.MockClient", c)
	} else {
		pass("llm.New 工厂：LLM_MODE=auto 且无 LLM_API_KEY 返回 *MockClient（离线 Mock）")
	}

	// auto 有 key -> OpenAI
	c, err = llm.New(config.Config{
		LLMMode:    "auto",
		LLMAPIKey:  "sk-test",
		LLMBaseURL: "https://example.com/v1",
		LLMModel:   "gpt-4o-mini",
		LLMTimeout: 10 * time.Second,
	})
	if err != nil {
		fail("llm.New 工厂：LLM_MODE=auto 有 key 返回错误: %v", err)
	} else if _, ok := c.(*llm.OpenAIClient); !ok {
		fail("llm.New 工厂：LLM_MODE=auto 有 key 返回类型 %T，期望 *llm.OpenAIClient", c)
	} else {
		pass("llm.New 工厂：LLM_MODE=auto 且有 LLM_API_KEY 返回 *OpenAIClient")
	}

	// live 无 key -> 明确错误
	c, err = llm.New(config.Config{LLMMode: "live"})
	if err == nil {
		fail("llm.New 工厂：LLM_MODE=live 缺少 LLM_API_KEY 未返回错误（返回类型 %T）", c)
	} else if !strings.Contains(err.Error(), "LLM_API_KEY") {
		fail("llm.New 工厂：LLM_MODE=live 缺少 key 的错误信息未提示 LLM_API_KEY: %v", err)
	} else {
		pass("llm.New 工厂：LLM_MODE=live 缺少 LLM_API_KEY 返回明确错误（%v）", err)
	}
}

func main() {
	ctx := context.Background()
	client := llm.NewMockClient()
	checkRoute(ctx, client)
	checkRoles(ctx, client)
	checkPhaseArtifact(ctx, client)
	checkSummary(ctx, client)
	checkSpeechStream(ctx, client)
	checkFactory()
	if failures > 0 {
		os.Exit(1)
	}
}
GO

info "执行独立行为验证程序（go run .）"
set +e
(cd "$VERIFY_DIR" && go run .) >"$LOG_DIR/verify.log" 2>"$LOG_DIR/verify.err"
VERIFY_RC=$?
set -e

PARSED_LINES=0
if [ -f "$LOG_DIR/verify.log" ]; then
  while IFS=$'\t' read -r kind rest || [ -n "${kind:-}" ]; do
    [ -n "${kind:-}" ] || continue
    case "$kind" in
      PASS)
        record_pass "$rest"
        PARSED_LINES=$((PARSED_LINES + 1))
        ;;
      FAIL)
        record_fail "$rest"
        PARSED_LINES=$((PARSED_LINES + 1))
        ;;
      SAMPLE)
        printf '[SAMPLE] %s\n' "$rest"
        ;;
      *)
        info "verify: $kind ${rest:-}"
        ;;
    esac
  done <"$LOG_DIR/verify.log"
fi

if [ "$VERIFY_RC" -ne 0 ]; then
  if [ "$PARSED_LINES" -eq 0 ]; then
    record_fail "独立行为验证程序编译/执行失败（退出码 $VERIFY_RC）"
  fi
  dump_log "$LOG_DIR/verify.err" 40
  dump_log "$LOG_DIR/verify.log" 80
fi

# =====================================================================
# 阶段 3：清理临时文件
# =====================================================================
section "阶段 3：清理临时文件"
if [ -n "$VERIFY_DIR" ] && [ -d "$VERIFY_DIR" ]; then
  rm -rf "$VERIFY_DIR"
fi
if [ -z "$VERIFY_DIR" ] || [ ! -e "$VERIFY_DIR" ]; then
  record_pass "临时 Go 验证程序目录已清理（未修改任何现有源码/测试）"
else
  record_fail "临时 Go 验证程序目录未清理: $VERIFY_DIR"
fi

rm -rf "$TMP_DIR"
if [ ! -e "$TMP_DIR" ]; then
  record_pass "临时日志目录已清理"
else
  record_fail "临时日志目录未清理: $TMP_DIR"
fi

# =====================================================================
# 汇总
# =====================================================================
section "P2 验收汇总"
for line in "${RESULT_LINES[@]}"; do
  printf '%s\n' "$line"
done
printf '\n通过: %d，失败: %d\n' "$PASS_COUNT" "$FAIL_COUNT"

if [ "$FAIL_COUNT" -gt 0 ]; then
  printf 'P2 验收结果: FAIL\n'
  exit 1
fi
printf 'P2 验收结果: PASS\n'
exit 0
