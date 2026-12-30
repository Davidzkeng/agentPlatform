package core

import (
	"reflect"
	"strings"
	"testing"

	"agentplatform/internal/store"
)

func TestGetProtocolAllFour(t *testing.T) {
	wantChecks := map[string][]string{
		store.ProtocolPlanning:          {"目标与范围明确", "关键步骤有负责人", "风险与依赖已列出"},
		store.ProtocolProblemSolving:    {"根因假设有证据支撑", "至少比较 2 个方案", "修复步骤可执行"},
		store.ProtocolVerification:      {"关键主张有证据", "冲突/反例已处理或列为未决", "结论明确"},
		store.ProtocolDecisionSelection: {"选项与标准明确", "各选项已比较", "选择有理由与实施待办"},
	}
	wantPhaseKeys := []string{PhaseKeyFrame, PhaseKeyPropose, PhaseKeyChallenge, PhaseKeyConverge}
	wantPhaseNames := map[string][]string{
		store.ProtocolPlanning:          {"目标与约束", "方案与分工", "风险与依赖", "计划收敛"},
		store.ProtocolProblemSolving:    {"现象与信息", "根因假设", "验证与方案比较", "修复计划收敛"},
		store.ProtocolVerification:      {"主张与证据", "逐条核验", "反例与冲突", "结论与置信度"},
		store.ProtocolDecisionSelection: {"选项与标准", "选项论证", "权衡与质询", "选择与理由"},
	}

	for key, checks := range wantChecks {
		t.Run(key, func(t *testing.T) {
			def, ok := GetProtocol(key)
			if !ok {
				t.Fatalf("GetProtocol(%q) not found", key)
			}
			if def.Key != key {
				t.Errorf("Key = %q, want %q", def.Key, key)
			}
			if strings.TrimSpace(def.Name) == "" || strings.TrimSpace(def.Description) == "" {
				t.Errorf("Name/Description should not be empty: %+v", def)
			}
			if len(def.Phases) != 4 {
				t.Fatalf("phases len = %d, want 4", len(def.Phases))
			}
			seenKeys := map[string]bool{}
			for i, ph := range def.Phases {
				if ph.Key != wantPhaseKeys[i] {
					t.Errorf("phase[%d].Key = %q, want %q", i, ph.Key, wantPhaseKeys[i])
				}
				if ph.Name != wantPhaseNames[key][i] {
					t.Errorf("phase[%d].Name = %q, want %q", i, ph.Name, wantPhaseNames[key][i])
				}
				if strings.TrimSpace(ph.Goal) == "" || strings.TrimSpace(ph.Instructions) == "" {
					t.Errorf("phase[%d] goal/instructions should not be empty", i)
				}
				if seenKeys[ph.Key] {
					t.Errorf("duplicate phase key %q", ph.Key)
				}
				seenKeys[ph.Key] = true
			}
			if !reflect.DeepEqual(def.CompletionChecks, checks) {
				t.Errorf("CompletionChecks = %v, want %v", def.CompletionChecks, checks)
			}
		})
	}
}

func TestGetProtocolUnknown(t *testing.T) {
	if _, ok := GetProtocol("unknown"); ok {
		t.Fatal("GetProtocol(unknown) should return false")
	}
	if _, ok := GetProtocol(""); ok {
		t.Fatal("GetProtocol(empty) should return false")
	}
}

func TestDefaultProtocol(t *testing.T) {
	if DefaultProtocol != store.ProtocolProblemSolving {
		t.Errorf("DefaultProtocol = %q, want %q", DefaultProtocol, store.ProtocolProblemSolving)
	}
	if _, ok := GetProtocol(DefaultProtocol); !ok {
		t.Errorf("default protocol %q must be defined", DefaultProtocol)
	}
}

func TestAllProtocolsAndKeys(t *testing.T) {
	all := AllProtocols()
	if len(all) != 4 {
		t.Fatalf("AllProtocols len = %d, want 4", len(all))
	}
	keys := ProtocolKeys()
	want := []string{store.ProtocolPlanning, store.ProtocolProblemSolving, store.ProtocolVerification, store.ProtocolDecisionSelection}
	if !reflect.DeepEqual(keys, want) {
		t.Fatalf("ProtocolKeys = %v, want %v", keys, want)
	}
	for i, p := range all {
		if p.Key != want[i] {
			t.Errorf("AllProtocols[%d].Key = %q, want %q", i, p.Key, want[i])
		}
	}

	// 返回副本：修改结果不应污染内置协议定义。
	all[0].Phases[0].Name = "被修改"
	again, _ := GetProtocol(store.ProtocolPlanning)
	if again.Phases[0].Name == "被修改" {
		t.Error("GetProtocol should return a defensive copy")
	}
	all[0].CompletionChecks[0] = "被修改"
	again2, _ := GetProtocol(store.ProtocolPlanning)
	if again2.CompletionChecks[0] == "被修改" {
		t.Error("AllProtocols should return a defensive copy")
	}
}
