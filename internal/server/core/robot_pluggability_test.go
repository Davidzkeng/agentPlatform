package core

import (
	"context"
	"testing"
	"time"

	"agentplatform/internal/llm"
	"agentplatform/internal/protocol"
	"agentplatform/internal/server/ws"
	"agentplatform/internal/store"
	"agentplatform/internal/tools"
)

func robotGetStatusCapability() tools.Capability {
	return tools.Capability{
		Name:        "get_status",
		Description: "查询机器人状态（电量/位置/当前任务）",
		InputSchema: map[string]any{
			"type":       "object",
			"properties": map[string]any{},
		},
	}
}

func robotPerformSkillCapability() tools.Capability {
	return tools.Capability{
		Name:        "perform_skill",
		Description: "下发机器人技能（导航/巡检/抓取）",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"skill": map[string]any{"type": "string"},
			},
			"required": []string{"skill"},
		},
	}
}

// TestP10CustomRobotPluginEngineInvocation 证明插拔性：
// 一个全新的第三方机器人插件（toolType=robot-gateway，能力 get_status/perform_skill）
// 只需注册进 tools.Registry，会议引擎即可完成工具规格下发、LLM tool_call 解析、
// 插件调用、工具消息落库、WS 广播与结果回灌，全过程不修改引擎/存储/协议代码。
func TestP10CustomRobotPluginEngineInvocation(t *testing.T) {
	f := newEngineFixture(t)

	plugin := newTestToolPlugin("robot-gateway", robotGetStatusCapability(), robotPerformSkillCapability())
	plugin.setInvokeHook(func(_ context.Context, _ tools.AgentSpec, inv tools.Invocation) (tools.Result, error) {
		switch inv.Capability {
		case "get_status":
			return tools.Result{Text: "ROBOT_STATUS_ONLINE battery=87 task=idle"}, nil
		case "perform_skill":
			return tools.Result{Text: "ROBOT_SKILL_ACCEPTED"}, nil
		default:
			t.Fatalf("unexpected capability: %s", inv.Capability)
			return tools.Result{}, nil
		}
	})
	registry := newTestRegistry(t, plugin)

	toolAgent := f.createToolAgent("P10机器人网关", "实体机器人专家", "robot-gateway", `{"baseUrl":"http://robot.local:8080"}`)
	meeting := f.createMeetingWithTools(
		"请机器人专家评估园区巡检方案",
		store.ProtocolPlanning,
		1,
		f.pm.ID,
		[]store.MeetingParticipant{f.participant(f.pm, "产品经理", 0)},
		[]store.Agent{toolAgent},
	)

	hub := ws.NewHub()
	col := subscribeHub(t, hub, meeting.ID)
	fake := newDefaultEngineFake(f.pm.ID)
	fake.SetToolFn(func(_ context.Context, req llm.ChatRequest, onDelta func(string) error) (llm.AssistantTurn, error) {
		last := req.Messages[len(req.Messages)-1]
		if req.Hints.PhaseKey == "propose" && last.Role == "user" {
			return llm.AssistantTurn{
				ToolCalls:    []llm.ToolCall{{ID: "call_robot_1", Name: "tool_0_get_status", Arguments: `{}`}},
				FinishReason: "tool_calls",
			}, nil
		}
		if req.Hints.PhaseKey == "propose" && last.Role == "tool" {
			text := "结合工具意见：机器人当前在线（ROBOT_STATUS_ONLINE battery=87），建议先巡检电量充足区域"
			if err := callDeltas(text, onDelta); err != nil {
				return llm.AssistantTurn{}, err
			}
			return llm.AssistantTurn{Content: text, FinishReason: "stop"}, nil
		}
		text := "普通发言-" + req.Hints.PhaseKey
		if err := callDeltas(text, onDelta); err != nil {
			return llm.AssistantTurn{}, err
		}
		return llm.AssistantTurn{Content: text, FinishReason: "stop"}, nil
	})

	engine := NewMeetingEngine(f.st, fake, hub, 40, nil, registry)
	if err := engine.Start(context.Background(), meeting.ID); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitForStatus(t, f.st, meeting.ID, store.MeetingStatusAwaitingConfirmation, 10*time.Second)

	detail, err := f.st.GetMeetingDetail(context.Background(), meeting.ID)
	if err != nil {
		t.Fatalf("GetMeetingDetail: %v", err)
	}
	if len(detail.Messages) != 5 {
		t.Fatalf("messages len = %d, want 5: %+v", len(detail.Messages), detail.Messages)
	}
	toolMsg := detail.Messages[1]
	if toolMsg.SenderType != store.SenderTypeTool || toolMsg.SenderAgentID != toolAgent.ID ||
		toolMsg.SenderName != "P10机器人网关" || toolMsg.Role != "实体机器人专家" ||
		toolMsg.Content != "ROBOT_STATUS_ONLINE battery=87 task=idle" ||
		toolMsg.PhaseKey != "propose" {
		t.Fatalf("robot tool message mismatch: %+v", toolMsg)
	}
	finalMsg := detail.Messages[2]
	if finalMsg.SenderType != store.SenderTypeAgent ||
		finalMsg.Content != "结合工具意见：机器人当前在线（ROBOT_STATUS_ONLINE battery=87），建议先巡检电量充足区域" {
		t.Fatalf("participant final message mismatch: %+v", finalMsg)
	}

	// 引擎下发给 LLM 的工具规格来自动态注册的机器人插件（2 个能力），无需引擎认识该类型。
	toolReqs := fake.toolRequests()
	var proposeFirst *llm.ChatRequest
	for i := range toolReqs {
		if toolReqs[i].Hints.PhaseKey == "propose" {
			proposeFirst = &toolReqs[i]
			break
		}
	}
	if proposeFirst == nil {
		t.Fatal("propose tool request not found")
	}
	if len(proposeFirst.Tools) != 2 {
		t.Fatalf("robot tools len = %d, want 2: %+v", len(proposeFirst.Tools), proposeFirst.Tools)
	}
	if proposeFirst.Tools[0].Name != "tool_0_get_status" || proposeFirst.Tools[1].Name != "tool_0_perform_skill" {
		t.Errorf("robot tool spec names mismatch: %+v", proposeFirst.Tools)
	}

	// 插件实际收到调用，会议上下文完整透传。
	invocations := plugin.invocationsSnapshot()
	if len(invocations) != 1 {
		t.Fatalf("robot invocations len = %d, want 1: %+v", len(invocations), invocations)
	}
	inv := invocations[0]
	if inv.Capability != "get_status" || string(inv.Arguments) != `{}` {
		t.Errorf("robot invocation mismatch: %+v", inv)
	}
	if inv.Agent.ToolType != "robot-gateway" || inv.Agent.Name != "P10机器人网关" || inv.Agent.AgentID != toolAgent.ID {
		t.Errorf("robot invocation agent spec mismatch: %+v", inv.Agent)
	}
	if inv.Context.MeetingID != meeting.ID || inv.Context.Topic != "请机器人专家评估园区巡检方案" ||
		inv.Context.PhaseKey != "propose" || inv.Context.Protocol != store.ProtocolPlanning {
		t.Errorf("robot invocation context mismatch: %+v", inv.Context)
	}
	if len(inv.Context.Transcript) == 0 {
		t.Error("robot invocation context transcript should not be empty")
	}

	// WS：机器人工具的 running/done 状态与工具消息均实时广播。
	waitForEventCount(t, col, protocol.TypeToolStatus, 2, 2*time.Second)
	statusEvents := eventsOfType(col.snapshot(), protocol.TypeToolStatus)
	running := statusEvents[0]
	if running["toolType"] != "robot-gateway" || running["capability"] != "get_status" ||
		running["agentId"] != toolAgent.ID || running["name"] != "P10机器人网关" ||
		running["status"] != "running" || running["phaseKey"] != "propose" {
		t.Errorf("robot running tool.status mismatch: %+v", running)
	}
	if statusEvents[1]["status"] != "done" || statusEvents[1]["capability"] != "get_status" {
		t.Errorf("robot done tool.status mismatch: %+v", statusEvents[1])
	}
	foundToolMessageEvent := false
	for _, ev := range eventsOfType(col.snapshot(), protocol.TypeMessageCreated) {
		msg, _ := ev["message"].(map[string]any)
		if msg != nil && msg["senderType"] == store.SenderTypeTool &&
			msg["content"] == "ROBOT_STATUS_ONLINE battery=87 task=idle" {
			foundToolMessageEvent = true
		}
	}
	if !foundToolMessageEvent {
		t.Error("robot tool message.created event not broadcast")
	}
}
