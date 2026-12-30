package protocol

import (
	"encoding/json"
	"testing"
	"time"

	"agentplatform/internal/store"
)

func marshalToMap(t *testing.T, event any) map[string]any {
	t.Helper()
	data, err := json.Marshal(event)
	if err != nil {
		t.Fatalf("marshal %T: %v", event, err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("unmarshal %T: %v (%s)", event, err, data)
	}
	return m
}

func TestEventTypesAndCamelCase(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	msg := store.Message{
		ID: "msg-1", MeetingID: "m-1", PhaseKey: "frame", PhaseIndex: 0, Round: 1,
		SenderType: store.SenderTypeAgent, SenderAgentID: "a-1", SenderName: "产品经理",
		Role: "产品经理", Content: "发言内容", CreatedAt: now,
	}
	artifact := store.PhaseArtifact{
		Summary:          "阶段小结",
		KeyFindings:      []string{"发现一"},
		Decisions:        []string{"决议一"},
		UnresolvedIssues: []string{"未决一"},
	}
	summary := MeetingSummaryEvent{
		Type:             TypeMeetingSummary,
		MeetingID:        "m-1",
		Summary:          "总结",
		KeyPoints:        []string{"要点一"},
		Decisions:        []string{"决议一"},
		UnresolvedIssues: []store.UnresolvedIssue{{ID: "u-1", Text: "未决", PhaseKey: "challenge", Status: store.UnresolvedIssueStatusOpen}},
		CompletionCheck:  []store.CompletionCheckItem{{Item: "目标与范围明确", Passed: true, Note: "已明确"}},
		ActionItems:      []store.ActionItem{{ID: "ai-1", MeetingID: "m-1", Title: "待办", Priority: store.PriorityHigh, Status: store.ActionItemStatusPendingConfirm}},
	}

	tests := []struct {
		name       string
		event      any
		wantType   string
		wantFields []string
		encode     func() any
	}{
		{
			name:       "meeting.status",
			event:      MeetingStatusEvent{Type: TypeMeetingStatus, MeetingID: "m-1", Status: store.MeetingStatusRunning, CurrentPhaseKey: "frame"},
			wantType:   TypeMeetingStatus,
			wantFields: []string{"type", "meetingId", "status", "currentPhaseKey"},
			encode: func() any {
				return &MeetingStatusEvent{}
			},
		},
		{
			name:       "meeting.phase",
			event:      MeetingPhaseEvent{Type: TypeMeetingPhase, MeetingID: "m-1", PhaseKey: "frame", PhaseIndex: 0, PhaseName: "目标与约束", Status: store.PhaseStatusRunning},
			wantType:   TypeMeetingPhase,
			wantFields: []string{"type", "meetingId", "phaseKey", "phaseIndex", "phaseName", "status"},
			encode: func() any {
				return &MeetingPhaseEvent{}
			},
		},
		{
			name:       "phase.artifact",
			event:      PhaseArtifactEvent{Type: TypePhaseArtifact, MeetingID: "m-1", PhaseKey: "frame", Artifact: artifact},
			wantType:   TypePhaseArtifact,
			wantFields: []string{"type", "meetingId", "phaseKey", "artifact"},
			encode: func() any {
				return &PhaseArtifactEvent{}
			},
		},
		{
			name:       "message.delta",
			event:      MessageDeltaEvent{Type: TypeMessageDelta, MeetingID: "m-1", MessageID: "msg-1", AgentID: "a-1", PhaseKey: "frame", PhaseIndex: 0, Round: 1, Delta: "增量"},
			wantType:   TypeMessageDelta,
			wantFields: []string{"type", "meetingId", "messageId", "agentId", "phaseKey", "phaseIndex", "round", "delta"},
			encode: func() any {
				return &MessageDeltaEvent{}
			},
		},
		{
			name:       "message.created",
			event:      MessageCreatedEvent{Type: TypeMessageCreated, MeetingID: "m-1", Message: msg},
			wantType:   TypeMessageCreated,
			wantFields: []string{"type", "meetingId", "message"},
			encode: func() any {
				return &MessageCreatedEvent{}
			},
		},
		{
			name: "tool.status",
			event: ToolStatusEvent{
				Type: TypeToolStatus, MeetingID: "m-1", PhaseKey: "frame", AgentID: "tool-agent-1",
				Name: "代码评审专家", ToolType: "cli", Capability: "consult", Status: "running",
			},
			wantType:   TypeToolStatus,
			wantFields: []string{"type", "meetingId", "phaseKey", "agentId", "name", "toolType", "capability", "status"},
			encode: func() any {
				return &ToolStatusEvent{}
			},
		},
		{
			name:       "meeting.summary",
			event:      summary,
			wantType:   TypeMeetingSummary,
			wantFields: []string{"type", "meetingId", "summary", "keyPoints", "decisions", "unresolvedIssues", "completionCheck", "actionItems"},
			encode: func() any {
				return &MeetingSummaryEvent{}
			},
		},
		{
			name:       "action_items.updated",
			event:      ActionItemsUpdatedEvent{Type: TypeActionItemsUpdated, MeetingID: "m-1", ActionItems: []store.ActionItem{summary.ActionItems[0]}},
			wantType:   TypeActionItemsUpdated,
			wantFields: []string{"type", "meetingId", "actionItems"},
			encode: func() any {
				return &ActionItemsUpdatedEvent{}
			},
		},
		{
			name:       "error",
			event:      ErrorEvent{Type: TypeError, MeetingID: "m-1", Message: "缺少 meetingId"},
			wantType:   TypeError,
			wantFields: []string{"type", "meetingId", "message"},
			encode: func() any {
				return &ErrorEvent{}
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := marshalToMap(t, tc.event)
			if m["type"] != tc.wantType {
				t.Errorf("type = %v, want %q", m["type"], tc.wantType)
			}
			for _, field := range tc.wantFields {
				if _, ok := m[field]; !ok {
					t.Errorf("missing field %q in JSON: %v", field, m)
				}
			}

			data, err := json.Marshal(tc.event)
			if err != nil {
				t.Fatalf("marshal event: %v", err)
			}
			decoded := tc.encode()
			if err := json.Unmarshal(data, decoded); err != nil {
				t.Fatalf("unmarshal event: %v (%s)", err, data)
			}
			if decodedMap := marshalToMap(t, decoded); decodedMap["type"] != tc.wantType {
				t.Errorf("round-trip type = %v, want %q", decodedMap["type"], tc.wantType)
			}
		})
	}
}

func TestToolStatusEventFailedIncludesErrorAndRoundTrip(t *testing.T) {
	original := ToolStatusEvent{
		Type: TypeToolStatus, MeetingID: "m-1", PhaseKey: "challenge", AgentID: "a-1",
		Name: "代码评审专家", ToolType: "cli", Capability: "consult", Status: "failed", Error: "cli 执行超时",
	}
	data, err := json.Marshal(original)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var decoded ToolStatusEvent
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if decoded != original {
		t.Fatalf("decoded = %+v, want %+v", decoded, original)
	}
	m := marshalToMap(t, ToolStatusEvent{Type: TypeToolStatus, MeetingID: "m-1", Status: "done"})
	if _, ok := m["error"]; ok {
		t.Errorf("error should be omitted when empty: %v", m)
	}
}

func TestMeetingStatusEventOmitEmptyPhaseKey(t *testing.T) {
	m := marshalToMap(t, MeetingStatusEvent{Type: TypeMeetingStatus, MeetingID: "m-1", Status: store.MeetingStatusDraft})
	if _, ok := m["currentPhaseKey"]; ok {
		t.Errorf("currentPhaseKey should be omitted when empty: %v", m)
	}
}

func TestPhaseArtifactEventRoundTrip(t *testing.T) {
	original := PhaseArtifactEvent{
		Type:      TypePhaseArtifact,
		MeetingID: "m-1",
		PhaseKey:  "challenge",
		Artifact: store.PhaseArtifact{
			Summary:          "小结",
			KeyFindings:      []string{"发现一", "发现二"},
			Decisions:        []string{"决议一"},
			UnresolvedIssues: []string{"未决一"},
		},
	}
	data, err := json.Marshal(original)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var decoded PhaseArtifactEvent
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if decoded.Type != TypePhaseArtifact || decoded.MeetingID != "m-1" || decoded.PhaseKey != "challenge" {
		t.Fatalf("decoded event mismatch: %+v", decoded)
	}
	if decoded.Artifact.Summary != "小结" || len(decoded.Artifact.KeyFindings) != 2 ||
		len(decoded.Artifact.Decisions) != 1 || len(decoded.Artifact.UnresolvedIssues) != 1 {
		t.Fatalf("decoded artifact mismatch: %+v", decoded.Artifact)
	}
}

func TestMessageCreatedEventRoundTrip(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	original := MessageCreatedEvent{
		Type:      TypeMessageCreated,
		MeetingID: "m-1",
		Message: store.Message{
			ID: "msg-1", MeetingID: "m-1", PhaseKey: "propose", PhaseIndex: 1, Round: 2,
			SenderType: store.SenderTypeSystem, SenderName: "系统", Content: "内容", CreatedAt: now,
		},
	}
	data, err := json.Marshal(original)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var decoded MessageCreatedEvent
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if decoded.Type != TypeMessageCreated || decoded.MeetingID != "m-1" ||
		decoded.Message.ID != "msg-1" || decoded.Message.PhaseKey != "propose" ||
		decoded.Message.PhaseIndex != 1 || decoded.Message.Round != 2 || !decoded.Message.CreatedAt.Equal(now) {
		t.Fatalf("decoded message event mismatch: %+v", decoded)
	}
}

func TestClientMessageDecode(t *testing.T) {
	tests := []struct {
		raw  string
		want ClientMessage
	}{
		{raw: `{"type":"subscribe","meetingId":"m-1"}`, want: ClientMessage{Type: TypeSubscribe, MeetingID: "m-1"}},
		{raw: `{"type":"unsubscribe","meetingId":"m-2"}`, want: ClientMessage{Type: TypeUnsubscribe, MeetingID: "m-2"}},
		{raw: `{"type":"subscribe"}`, want: ClientMessage{Type: TypeSubscribe}},
	}
	for _, tc := range tests {
		var got ClientMessage
		if err := json.Unmarshal([]byte(tc.raw), &got); err != nil {
			t.Fatalf("unmarshal %s: %v", tc.raw, err)
		}
		if got != tc.want {
			t.Errorf("decoded = %+v, want %+v", got, tc.want)
		}
	}

	data, err := json.Marshal(ClientMessage{Type: TypeSubscribe, MeetingID: "m-1"})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("unmarshal map: %v", err)
	}
	if m["type"] != TypeSubscribe || m["meetingId"] != "m-1" {
		t.Errorf("client message JSON = %v", m)
	}
}
