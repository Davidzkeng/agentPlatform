package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// MockClient 是确定性、无网络、无随机的 Mock LLM 实现。
type MockClient struct{}

var (
	_ Client            = (*MockClient)(nil)
	_ ToolCallingClient = (*MockClient)(nil)
)

// NewMockClient 构造 Mock 客户端。
func NewMockClient() *MockClient {
	return &MockClient{}
}

// Chat 返回确定性的完整 Mock 响应。
func (m *MockClient) Chat(ctx context.Context, req ChatRequest) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return m.respond(req)
}

// ChatStream 将完整 Mock 响应按固定 rune 分片依次回调 onDelta。
func (m *MockClient) ChatStream(ctx context.Context, req ChatRequest, onDelta func(delta string) error) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	full, err := m.respond(req)
	if err != nil {
		return "", err
	}
	const chunkSize = 8
	runes := []rune(full)
	for start := 0; start < len(runes); start += chunkSize {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		end := start + chunkSize
		if end > len(runes) {
			end = len(runes)
		}
		if onDelta != nil {
			if err := onDelta(string(runes[start:end])); err != nil {
				return "", err
			}
		}
	}
	return full, nil
}

// ChatWithTools 在 Mock 模式下模拟确定性工具调用：
//   - Tools 非空且最后一条为 user，内容命中工具名/Agent 名或关键词时返回工具调用；
//   - Tools 非空且最后一条为 tool 时引用工具结果给出最终发言；
//   - 其余情况与 ChatStream 的 speech 逻辑完全一致。
func (m *MockClient) ChatWithTools(ctx context.Context, req ChatRequest, onDelta func(delta string) error) (AssistantTurn, error) {
	if err := ctx.Err(); err != nil {
		return AssistantTurn{}, err
	}
	if len(req.Tools) > 0 && len(req.Messages) > 0 {
		last := req.Messages[len(req.Messages)-1]
		switch strings.ToLower(strings.TrimSpace(last.Role)) {
		case "user":
			if spec, ok := matchMockTool(req.Tools, last.Content); ok {
				arguments := "{}"
				if toolHasQuestionParam(spec.Parameters) {
					question := strings.TrimSpace(req.Hints.Topic)
					if question == "" {
						question = lastUserMessage(req.Messages)
					}
					question = truncateRunes(question, 60)
					if data, err := json.Marshal(map[string]string{"question": question}); err == nil {
						arguments = string(data)
					}
				}
				return AssistantTurn{
					ToolCalls: []ToolCall{{
						ID:        "call_mock_1",
						Name:      spec.Name,
						Arguments: arguments,
					}},
					FinishReason: "tool_calls",
				}, nil
			}
		case "tool":
			snippet := []rune(strings.TrimSpace(last.Content))
			if len(snippet) > 120 {
				snippet = snippet[:120]
			}
			text := "结合工具意见：" + string(snippet) + "..."
			if err := streamMockText(ctx, text, onDelta); err != nil {
				return AssistantTurn{}, err
			}
			return AssistantTurn{Content: text, FinishReason: "stop"}, nil
		}
	}
	full, err := m.respond(req)
	if err != nil {
		return AssistantTurn{}, err
	}
	if err := streamMockText(ctx, full, onDelta); err != nil {
		return AssistantTurn{}, err
	}
	return AssistantTurn{Content: full, FinishReason: "stop"}, nil
}

func streamMockText(ctx context.Context, full string, onDelta func(delta string) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if onDelta == nil {
		return nil
	}
	const chunkSize = 8
	runes := []rune(full)
	for start := 0; start < len(runes); start += chunkSize {
		if err := ctx.Err(); err != nil {
			return err
		}
		end := start + chunkSize
		if end > len(runes) {
			end = len(runes)
		}
		if err := onDelta(string(runes[start:end])); err != nil {
			return err
		}
	}
	return nil
}

var mockToolTriggerKeywords = []string{"专家", "技术评估", "风险评估", "咨询", "代码评审"}

func matchMockTool(specs []ToolSpec, content string) (ToolSpec, bool) {
	lowerContent := strings.ToLower(content)
	for _, spec := range specs {
		if name := strings.ToLower(strings.TrimSpace(spec.Name)); name != "" && strings.Contains(lowerContent, name) {
			return spec, true
		}
		if display := strings.ToLower(mockToolDisplayName(spec)); display != "" && strings.Contains(lowerContent, display) {
			return spec, true
		}
	}
	for _, keyword := range mockToolTriggerKeywords {
		if strings.Contains(content, keyword) {
			return specs[0], true
		}
	}
	return ToolSpec{}, false
}

func mockToolDisplayName(spec ToolSpec) string {
	desc := strings.TrimSpace(spec.Description)
	desc = strings.TrimPrefix(desc, "工具：")
	if idx := strings.Index(desc, "（"); idx > 0 {
		return strings.TrimSpace(desc[:idx])
	}
	return ""
}

func toolHasQuestionParam(params map[string]any) bool {
	if params == nil {
		return false
	}
	props, ok := params["properties"].(map[string]any)
	if !ok {
		return false
	}
	_, ok = props["question"]
	return ok
}

func (m *MockClient) respond(req ChatRequest) (string, error) {
	switch req.Kind {
	case KindRoute:
		return mockRoute(req), nil
	case KindRoles:
		return mockRoles(req)
	case KindPhaseArtifact:
		return mockPhaseArtifact(req)
	case KindSummary:
		return mockSummary(req)
	case KindTool:
		return mockTool(req), nil
	case KindSpeech:
		return mockSpeech(req), nil
	default:
		return mockSpeech(req), nil
	}
}

type mockRouteResponse struct {
	Protocol string `json:"protocol"`
	Reason   string `json:"reason"`
}

var routeRuleOrder = []struct {
	protocol string
	label    string
	keywords []string
}{
	{protocol: "planning", label: "计划类", keywords: []string{"计划", "排期", "里程碑"}},
	{protocol: "problem_solving", label: "问题排查类", keywords: []string{"故障", "报错", "根因", "排查"}},
	{protocol: "verification", label: "核验类", keywords: []string{"验证", "规则", "证据", "一致性", "检查"}},
	{protocol: "decision_selection", label: "决策类", keywords: []string{"选型", "对比", "选择", "决策"}},
}

func mockRoute(req ChatRequest) string {
	topic := strings.TrimSpace(req.Hints.Topic)
	if topic == "" {
		topic = lastUserMessage(req.Messages)
	}
	displayTopic := truncateRunes(topic, 40)
	if displayTopic == "" {
		displayTopic = "本次会议议题"
	}

	resp := mockRouteResponse{
		Protocol: "problem_solving",
		Reason:   fmt.Sprintf("Mock 规则路由：议题「%s」未命中特定协议关键词，默认使用 problem_solving 协议", displayTopic),
	}
	for _, rule := range routeRuleOrder {
		matched := ""
		for _, kw := range rule.keywords {
			if strings.Contains(topic, kw) {
				matched = kw
				break
			}
		}
		if matched != "" {
			resp.Protocol = rule.protocol
			resp.Reason = fmt.Sprintf("Mock 规则路由：议题「%s」命中%s关键词「%s」，选择 %s 协议", displayTopic, rule.label, matched, rule.protocol)
			break
		}
	}

	data, err := json.Marshal(resp)
	if err != nil {
		return "{}"
	}
	return string(data)
}

type mockRole struct {
	Name             string `json:"name"`
	Role             string `json:"role"`
	Responsibilities string `json:"responsibilities"`
	SystemPrompt     string `json:"systemPrompt"`
}

type mockRolesResponse struct {
	Roles []mockRole `json:"roles"`
}

var mockRoleTemplates = []mockRole{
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

var roleCountPattern = regexp.MustCompile(`角色数量\s*[:：]\s*(\d+)`)

func mockRoles(req ChatRequest) (string, error) {
	count := resolveRoleCount(req.Hints, req.Messages)
	roles := make([]mockRole, 0, count)
	roles = append(roles, mockRoleTemplates[:count]...)
	data, err := json.Marshal(mockRolesResponse{Roles: roles})
	if err != nil {
		return "", fmt.Errorf("llm: marshal mock roles: %w", err)
	}
	return string(data), nil
}

func resolveRoleCount(hints RequestHints, messages []Message) int {
	count := hints.RoleCount
	if count <= 0 {
		count = parseRoleCount(messages)
	}
	if count <= 0 {
		count = 4
	}
	if count < 2 {
		count = 2
	}
	if count > 8 {
		count = 8
	}
	return count
}

func parseRoleCount(messages []Message) int {
	for i := len(messages) - 1; i >= 0; i-- {
		if strings.EqualFold(messages[i].Role, "user") {
			if n := matchRoleCount(messages[i].Content); n > 0 {
				return n
			}
		}
	}
	for i := len(messages) - 1; i >= 0; i-- {
		if n := matchRoleCount(messages[i].Content); n > 0 {
			return n
		}
	}
	return 0
}

func matchRoleCount(content string) int {
	m := roleCountPattern.FindStringSubmatch(content)
	if len(m) != 2 {
		return 0
	}
	n, err := strconv.Atoi(m[1])
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

type mockPhaseArtifactResponse struct {
	Summary          string   `json:"summary"`
	KeyFindings      []string `json:"keyFindings"`
	Decisions        []string `json:"decisions"`
	UnresolvedIssues []string `json:"unresolvedIssues"`
}

func mockPhaseArtifact(req ChatRequest) (string, error) {
	h := req.Hints
	topic := resolveTopic(h.Topic, req.Messages, 60)
	phaseKey := strings.TrimSpace(h.PhaseKey)
	phaseName := strings.TrimSpace(h.PhaseName)
	if phaseName == "" {
		phaseName = phaseNameForKey(phaseKey)
	}
	if phaseName == "" {
		phaseName = "当前阶段"
	}
	agentRole := strings.TrimSpace(h.AgentRole)
	if agentRole == "" {
		agentRole = "会议主持人"
	}

	artifact := mockPhaseArtifactResponse{
		Summary: fmt.Sprintf(
			"Mock 阶段产物：作为%s，基于 %d 条发言整理了「%s」在「%s」阶段的讨论结果。",
			agentRole, len(req.Messages), topic, phaseName,
		),
		KeyFindings: []string{
			fmt.Sprintf("「%s」的核心目标与约束在「%s」阶段已初步明确。", topic, phaseName),
			"各参与角色已按分工给出观点，并识别出需要持续跟踪的关键事项。",
		},
		Decisions: []string{
			fmt.Sprintf("按「%s」的共识继续推进下一阶段讨论，并由各角色落实对应任务。", topic),
		},
		UnresolvedIssues: []string{},
	}

	if phaseKey == "challenge" {
		artifact.KeyFindings = append(artifact.KeyFindings, "质询阶段暴露出部分风险与依赖仍需进一步验证。")
		artifact.UnresolvedIssues = []string{
			fmt.Sprintf("「%s」中的关键风险与依赖尚未完全确认，需要在收敛阶段继续跟踪。", topic),
		}
	}

	data, err := json.Marshal(artifact)
	if err != nil {
		return "", fmt.Errorf("llm: marshal mock phase artifact: %w", err)
	}
	return string(data), nil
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

type mockSummaryResponse struct {
	Summary          string                `json:"summary"`
	KeyPoints        []string              `json:"keyPoints"`
	Decisions        []string              `json:"decisions"`
	UnresolvedIssues []string              `json:"unresolvedIssues"`
	CompletionCheck  []mockCompletionCheck `json:"completionCheck"`
	ActionItems      []mockActionItem      `json:"actionItems"`
}

func mockSummary(req ChatRequest) (string, error) {
	h := req.Hints
	topic := resolveTopic(h.Topic, req.Messages, 60)

	resp := mockSummaryResponse{
		Summary: fmt.Sprintf("Mock 总结：本次会议围绕「%s」进行了充分讨论，形成了关键要点、决议、未决问题与待办分工。", topic),
		KeyPoints: []string{
			fmt.Sprintf("明确了「%s」的目标、范围与关键约束。", topic),
			"各参与角色按分工达成共识，并识别了主要风险与依赖。",
			"形成了可执行的分工待办，待人工确认后开工。",
		},
		Decisions: []string{
			fmt.Sprintf("决定按当前收敛方案推进「%s」。", topic),
			"由各负责人按待办清单执行并持续同步进展。",
		},
		UnresolvedIssues: []string{
			fmt.Sprintf("「%s」的部分实施细节仍需在开工后持续跟踪确认。", topic),
		},
	}

	checkItems := h.CompletionCheckItems
	if len(checkItems) == 0 {
		checkItems = []string{"目标与范围明确", "关键步骤有负责人", "风险与依赖已列出"}
	}
	resp.CompletionCheck = make([]mockCompletionCheck, 0, len(checkItems))
	for _, item := range checkItems {
		resp.CompletionCheck = append(resp.CompletionCheck, mockCompletionCheck{
			Item:   item,
			Passed: true,
			Note:   "Mock 评估通过",
		})
	}

	titles := []string{
		fmt.Sprintf("明确「%s」的目标与范围", topic),
		fmt.Sprintf("落实「%s」的分工与排期", topic),
		fmt.Sprintf("跟踪「%s」的风险与验收", topic),
	}
	descriptions := []string{
		fmt.Sprintf("梳理「%s」的目标、边界与关键约束，形成书面结论。", topic),
		fmt.Sprintf("根据决议拆解「%s」的关键步骤，明确负责人与时间节点。", topic),
		fmt.Sprintf("整理「%s」的风险与依赖清单，制定验收标准并跟踪闭环。", topic),
	}
	priorities := []string{"high", "medium", "low"}

	resp.ActionItems = make([]mockActionItem, 0, len(titles))
	for i := range titles {
		item := mockActionItem{
			Title:       titles[i],
			Description: descriptions[i],
			Priority:    priorities[i],
		}
		if len(h.ParticipantIDs) > 0 {
			id := h.ParticipantIDs[i%len(h.ParticipantIDs)]
			item.AssigneeAgentID = &id
		}
		resp.ActionItems = append(resp.ActionItems, item)
	}

	data, err := json.Marshal(resp)
	if err != nil {
		return "", fmt.Errorf("llm: marshal mock summary: %w", err)
	}
	return string(data), nil
}

func mockSpeech(req ChatRequest) string {
	h := req.Hints
	topic := resolveTopic(h.Topic, req.Messages, 60)

	phaseKey := strings.TrimSpace(h.PhaseKey)
	phaseName := strings.TrimSpace(h.PhaseName)
	if phaseName == "" {
		phaseName = phaseNameForKey(phaseKey)
	}
	if phaseName == "" {
		phaseName = "讨论"
	}
	agentName := strings.TrimSpace(h.AgentName)
	if agentName == "" {
		agentName = "智能体"
	}
	agentRole := strings.TrimSpace(h.AgentRole)
	if agentRole == "" {
		agentRole = "参会成员"
	}

	var sentences []string
	sentences = append(sentences, fmt.Sprintf("我是%s（%s），在「%s」阶段，%s。", agentName, agentRole, phaseName, phaseFocus(phaseKey)))

	switch classifyRole(agentRole + " " + agentName) {
	case "host":
		sentences = append(sentences, hostPhaseSentence(phaseKey, topic))
		sentences = append(sentences, "讨论中请回应前文观点、避免重复，我会记录共识与分歧并推动阶段产出与待办落实。")
	case "product":
		sentences = append(sentences, productPhaseSentence(phaseKey, topic))
		sentences = append(sentences, "对边界不清的需求，建议补充验证项并纳入后续持续跟踪。")
	case "dev":
		sentences = append(sentences, devPhaseSentence(phaseKey, topic))
		sentences = append(sentences, "涉及跨团队依赖的部分，我会同步给出负责人和时间节点。")
	case "test":
		sentences = append(sentences, testPhaseSentence(phaseKey, topic))
		sentences = append(sentences, "未覆盖的风险会记录为未决问题，持续在后续阶段跟踪闭环。")
	default:
		sentences = append(sentences, fmt.Sprintf("结合议题「%s」，我建议明确关键结论、责任人与时间节点。", topic))
		sentences = append(sentences, "我会结合前文发言补充自己的判断，避免重复已有观点，并支持形成阶段共识。")
	}
	return strings.Join(sentences, "")
}

func mockTool(req ChatRequest) string {
	h := req.Hints
	topic := resolveTopic(h.Topic, req.Messages, 60)

	phaseName := strings.TrimSpace(h.PhaseName)
	if phaseName == "" {
		phaseName = phaseNameForKey(h.PhaseKey)
	}
	if phaseName == "" {
		phaseName = "当前阶段"
	}
	agentName := strings.TrimSpace(h.AgentName)
	if agentName == "" {
		agentName = "工具智能体"
	}
	agentRole := strings.TrimSpace(h.AgentRole)
	if agentRole == "" {
		agentRole = "外部工具"
	}
	identity := fmt.Sprintf("%s（%s）", agentName, agentRole)

	var sentences []string
	sentences = append(sentences, fmt.Sprintf("作为%s，针对议题「%s」在「%s」阶段的工具咨询，我给出如下意见。", identity, topic, phaseName))
	sentences = append(sentences, "建议先明确该问题的目标与约束，结合当前讨论记录补齐关键证据、依赖与风险。")
	sentences = append(sentences, fmt.Sprintf("围绕「%s」可优先采用最小可验证方案推进，并将尚未确认的风险记录为未决问题持续跟踪。", topic))
	return strings.Join(sentences, "")
}

func phaseFocus(phaseKey string) string {
	switch phaseKey {
	case "frame":
		return "我建议先厘清目标、范围与关键约束"
	case "propose":
		return "我建议给出可落地的方案与分工安排"
	case "challenge":
		return "我建议重点审视风险、反例与依赖"
	case "converge":
		return "我建议推动形成明确决议与后续待办"
	default:
		return "我建议围绕议题给出务实、可执行的观点"
	}
}

func hostPhaseSentence(phaseKey, topic string) string {
	switch phaseKey {
	case "frame":
		return fmt.Sprintf("围绕议题「%s」，请各角色先说明目标、约束与关注点，我来统一会议节奏。", topic)
	case "propose":
		return fmt.Sprintf("围绕议题「%s」，请各角色给出可落地的方案与分工建议，并说明所需资源。", topic)
	case "challenge":
		return fmt.Sprintf("围绕议题「%s」，请大家聚焦风险、反例与依赖，把分歧点明确记录下来。", topic)
	case "converge":
		return fmt.Sprintf("围绕议题「%s」，请大家确认最终结论、负责人与时间节点，我负责汇总阶段产物。", topic)
	default:
		return fmt.Sprintf("围绕议题「%s」，请大家按分工依次发言，我会统一记录共识与分歧。", topic)
	}
}

func productPhaseSentence(phaseKey, topic string) string {
	switch phaseKey {
	case "frame":
		return fmt.Sprintf("从用户价值出发，我建议先明确「%s」的目标用户、核心场景与范围边界。", topic)
	case "propose":
		return fmt.Sprintf("我建议围绕「%s」按优先级拆解方案，优先保障高价值需求。", topic)
	case "challenge":
		return fmt.Sprintf("针对「%s」，我会重点审视需求假设与取舍，避免范围蔓延影响整体交付。", topic)
	case "converge":
		return fmt.Sprintf("针对「%s」，我确认当前需求范围，并会在待办中标注需要持续验证的用户场景。", topic)
	default:
		return fmt.Sprintf("从产品视角看，我建议围绕「%s」优先明确目标用户与核心价值。", topic)
	}
}

func devPhaseSentence(phaseKey, topic string) string {
	switch phaseKey {
	case "frame":
		return fmt.Sprintf("从技术可行性看，「%s」需要先确认现有架构约束与依赖条件。", topic)
	case "propose":
		return fmt.Sprintf("我建议把「%s」拆分为可验证的里程碑，明确接口、数据与依赖关系。", topic)
	case "challenge":
		return fmt.Sprintf("针对「%s」，我关注实现成本与稳定性风险，高风险项应准备备选方案与回滚预案。", topic)
	case "converge":
		return fmt.Sprintf("针对「%s」，我确认技术方案与里程碑，并会按待办推进开发与联调。", topic)
	default:
		return fmt.Sprintf("从研发视角看，我建议把「%s」拆解为可验证的技术步骤并明确依赖。", topic)
	}
}

func testPhaseSentence(phaseKey, topic string) string {
	switch phaseKey {
	case "frame":
		return fmt.Sprintf("从测试与质量视角看，需要先明确「%s」的验收标准与回归范围。", topic)
	case "propose":
		return fmt.Sprintf("针对「%s」，我建议为关键结论补充可验证的证据与检查项，确保每条主张都能复查。", topic)
	case "challenge":
		return fmt.Sprintf("针对「%s」，我会构造反例与边界场景，检验方案的一致性与稳定性。", topic)
	case "converge":
		return fmt.Sprintf("针对「%s」，我确认验收标准与回归计划，并会跟踪未通过项直到闭环。", topic)
	default:
		return fmt.Sprintf("从测试视角看，我建议为「%s」补充明确的验收标准与验证证据。", topic)
	}
}

func classifyRole(s string) string {
	lower := strings.ToLower(s)
	switch {
	case strings.Contains(lower, "主持"), strings.Contains(lower, "项目经理"),
		strings.Contains(lower, "moderator"), strings.Contains(lower, "host"):
		return "host"
	case strings.Contains(lower, "产品"), strings.Contains(lower, "product"):
		return "product"
	case strings.Contains(lower, "测试"), strings.Contains(lower, "质量"), strings.Contains(lower, "验收"),
		strings.Contains(lower, "qa"), strings.Contains(lower, "test"):
		return "test"
	case strings.Contains(lower, "研发"), strings.Contains(lower, "技术"), strings.Contains(lower, "开发"),
		strings.Contains(lower, "架构"), strings.Contains(lower, "工程"),
		strings.Contains(lower, "engineer"), strings.Contains(lower, "developer"), strings.Contains(lower, "tech"):
		return "dev"
	default:
		return "generic"
	}
}

func phaseNameForKey(key string) string {
	switch strings.TrimSpace(key) {
	case "frame":
		return "目标与约束"
	case "propose":
		return "方案与分工"
	case "challenge":
		return "风险与质疑"
	case "converge":
		return "收敛与结论"
	default:
		return ""
	}
}

func lastUserMessage(messages []Message) string {
	for i := len(messages) - 1; i >= 0; i-- {
		if strings.EqualFold(messages[i].Role, "user") {
			if content := strings.TrimSpace(messages[i].Content); content != "" {
				return content
			}
		}
	}
	if len(messages) > 0 {
		return strings.TrimSpace(messages[len(messages)-1].Content)
	}
	return ""
}

func resolveTopic(hintTopic string, messages []Message, maxRunes int) string {
	topic := strings.TrimSpace(hintTopic)
	if topic == "" {
		topic = lastUserMessage(messages)
	}
	topic = truncateRunes(topic, maxRunes)
	if topic == "" {
		topic = "本次会议议题"
	}
	return topic
}

func truncateRunes(s string, max int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= max {
		return string(r)
	}
	return string(r[:max]) + "…"
}
