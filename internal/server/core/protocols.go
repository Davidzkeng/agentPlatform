// Package core 定义会议协议、协议路由、角色生成与会议编排引擎契约。
package core

import "agentplatform/internal/store"

// DefaultProtocol 是未命中任何路由规则时的默认协议。
const DefaultProtocol = store.ProtocolProblemSolving

// 固定阶段键（4 阶段顺序）。
const (
	PhaseKeyFrame     = "frame"
	PhaseKeyPropose   = "propose"
	PhaseKeyChallenge = "challenge"
	PhaseKeyConverge  = "converge"
)

// PhaseDef 描述协议中的一个阶段。
type PhaseDef struct {
	Key          string `json:"key"`
	Name         string `json:"name"`
	Goal         string `json:"goal"`
	Instructions string `json:"instructions"`
}

// ProtocolDef 描述一种会议协议：名称、说明、固定 4 阶段与完成检查清单。
type ProtocolDef struct {
	Key              string     `json:"key"`
	Name             string     `json:"name"`
	Description      string     `json:"description"`
	Phases           []PhaseDef `json:"phases"`
	CompletionChecks []string   `json:"completionChecks"`
}

var protocolDefs = []ProtocolDef{
	{
		Key:         store.ProtocolPlanning,
		Name:        "计划 planning",
		Description: "适用于计划、排期、步骤与安排类议题：明确目标约束、拆解方案分工、识别风险依赖并收敛计划。",
		Phases: []PhaseDef{
			{
				Key:          PhaseKeyFrame,
				Name:         "目标与约束",
				Goal:         "明确议题的目标、范围边界与关键约束条件。",
				Instructions: "围绕议题说明要达成的目标、不做什么（范围边界）、时间/资源/质量等约束，识别关键干系人与成功标准。",
			},
			{
				Key:          PhaseKeyPropose,
				Name:         "方案与分工",
				Goal:         "提出可落地的计划方案、关键步骤与角色分工。",
				Instructions: "拆解关键步骤与里程碑，给出时间节点、负责人建议与资源需求，说明前置依赖与协作接口。",
			},
			{
				Key:          PhaseKeyChallenge,
				Name:         "风险与依赖",
				Goal:         "审视计划中的风险、外部依赖与潜在阻塞并给出应对。",
				Instructions: "针对前序方案提出风险、依赖与反例，评估发生概率与影响，给出缓释措施并指出需要补充确认的事项。",
			},
			{
				Key:          PhaseKeyConverge,
				Name:         "计划收敛",
				Goal:         "收敛计划，明确负责人、时间节点与后续待办。",
				Instructions: "汇总共识与分歧，确认最终步骤、负责人、时间节点与风险应对，列出尚未解决的未决问题。",
			},
		},
		CompletionChecks: []string{"目标与范围明确", "关键步骤有负责人", "风险与依赖已列出"},
	},
	{
		Key:         store.ProtocolProblemSolving,
		Name:        "问题解决 problem_solving",
		Description: "适用于诊断问题、定位根因与提出修复方案：梳理现象信息、提出根因假设、验证并比较方案、收敛修复计划。",
		Phases: []PhaseDef{
			{
				Key:          PhaseKeyFrame,
				Name:         "现象与信息",
				Goal:         "明确问题现象、影响范围、已掌握信息与排查约束。",
				Instructions: "描述问题或故障的现象、发生时间、影响范围、已知线索与排查约束，区分已确认事实与待验证猜测。",
			},
			{
				Key:          PhaseKeyPropose,
				Name:         "根因假设",
				Goal:         "提出可能的根因假设及支撑证据。",
				Instructions: "基于现象与信息提出 1–3 个根因假设，说明各自的支持证据、反证条件与验证方式。",
			},
			{
				Key:          PhaseKeyChallenge,
				Name:         "验证与方案比较",
				Goal:         "验证根因假设并比较至少 2 个候选修复方案。",
				Instructions: "对根因假设进行验证与质询，比较至少 2 个修复方案的收益、成本、风险与可回滚性。",
			},
			{
				Key:          PhaseKeyConverge,
				Name:         "修复计划收敛",
				Goal:         "收敛根因结论与可执行的修复计划。",
				Instructions: "明确最可能的根因、选定修复方案、拆解修复步骤与验证/回滚安排，列出尚未解决的未决问题。",
			},
		},
		CompletionChecks: []string{"根因假设有证据支撑", "至少比较 2 个方案", "修复步骤可执行"},
	},
	{
		Key:         store.ProtocolVerification,
		Name:        "核验 verification",
		Description: "适用于规则、证据、主张与一致性的核验：明确主张与证据、逐条核验、处理反例与冲突、给出结论与置信度。",
		Phases: []PhaseDef{
			{
				Key:          PhaseKeyFrame,
				Name:         "主张与证据",
				Goal:         "明确待核验的主张、判定标准与已有证据。",
				Instructions: "列出需要核验的关键主张、判定标准与当前已有证据，标注证据来源与可信度。",
			},
			{
				Key:          PhaseKeyPropose,
				Name:         "逐条核验",
				Goal:         "对每条主张逐项核验并给出结论。",
				Instructions: "逐条核对主张与证据的一致性与完整性，标明通过、部分通过或不通过及判断依据。",
			},
			{
				Key:          PhaseKeyChallenge,
				Name:         "反例与冲突",
				Goal:         "构造反例、边界场景并处理证据冲突。",
				Instructions: "寻找反例、边界情况与相互冲突的证据，评估其对结论的影响，必要时列为未决问题。",
			},
			{
				Key:          PhaseKeyConverge,
				Name:         "结论与置信度",
				Goal:         "形成明确核验结论与置信度。",
				Instructions: "汇总核验结果，给出明确结论、置信度与剩余风险，列出需持续跟踪的未决问题。",
			},
		},
		CompletionChecks: []string{"关键主张有证据", "冲突/反例已处理或列为未决", "结论明确"},
	},
	{
		Key:         store.ProtocolDecisionSelection,
		Name:        "决策选择 decision_selection",
		Description: "适用于多选项、标准与约束下的选择：明确选项与标准、论证各选项、权衡质询、形成选择与理由。",
		Phases: []PhaseDef{
			{
				Key:          PhaseKeyFrame,
				Name:         "选项与标准",
				Goal:         "明确候选选项、决策标准与约束。",
				Instructions: "列出候选选项、评估标准（权重或优先级）与硬约束，确保各选项可比较。",
			},
			{
				Key:          PhaseKeyPropose,
				Name:         "选项论证",
				Goal:         "逐项论证各选项的优势、劣势与适用条件。",
				Instructions: "针对每个选项给出支持理由、成本收益与适用前提，引用前文信息与证据。",
			},
			{
				Key:          PhaseKeyChallenge,
				Name:         "权衡与质询",
				Goal:         "权衡各选项并质询关键假设与风险。",
				Instructions: "对比各选项在标准下的表现，质询假设、风险与不可逆代价，指出被忽略的因素。",
			},
			{
				Key:          PhaseKeyConverge,
				Name:         "选择与理由",
				Goal:         "形成明确选择、决策理由与实施待办。",
				Instructions: "确认最终选择与理由，说明放弃其他选项的原因，拆解实施待办与负责人，列出未决问题。",
			},
		},
		CompletionChecks: []string{"选项与标准明确", "各选项已比较", "选择有理由与实施待办"},
	},
}

// GetProtocol 按键查询协议定义。
func GetProtocol(key string) (ProtocolDef, bool) {
	for _, p := range protocolDefs {
		if p.Key == key {
			return cloneProtocol(p), true
		}
	}
	return ProtocolDef{}, false
}

// AllProtocols 返回 4 种协议定义（固定顺序）。
func AllProtocols() []ProtocolDef {
	out := make([]ProtocolDef, 0, len(protocolDefs))
	for _, p := range protocolDefs {
		out = append(out, cloneProtocol(p))
	}
	return out
}

// ProtocolKeys 返回 4 种协议的键（固定顺序）。
func ProtocolKeys() []string {
	keys := make([]string, 0, len(protocolDefs))
	for _, p := range protocolDefs {
		keys = append(keys, p.Key)
	}
	return keys
}

func cloneProtocol(p ProtocolDef) ProtocolDef {
	clone := p
	clone.Phases = append([]PhaseDef(nil), p.Phases...)
	clone.CompletionChecks = append([]string(nil), p.CompletionChecks...)
	return clone
}
