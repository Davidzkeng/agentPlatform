package api

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"agentplatform/internal/store"
)

func TestListActionItems(t *testing.T) {
	a := newTestAPI(t)
	f := setupMeetingFixture(t, a)

	rec := a.do(http.MethodGet, "/api/action-items", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"actionItems":[]`) {
		t.Fatalf("empty action items response = %d %s", rec.Code, rec.Body.String())
	}

	rec = a.do(http.MethodPost, "/api/environments/"+f.env.ID+"/meetings", map[string]any{"topic": "Q1 版本上线计划"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create meeting status = %d: %s", rec.Code, rec.Body.String())
	}
	meeting := decodeBody[store.MeetingDetail](t, rec)

	items := []store.ActionItem{
		{MeetingID: meeting.ID, Title: "已开工任务一", AssigneeAgentID: f.pm.ID, Priority: store.PriorityHigh, Status: store.ActionItemStatusOpen},
		{MeetingID: meeting.ID, Title: "已开工任务二", AssigneeAgentID: f.dev.ID, Priority: store.PriorityMedium, Status: store.ActionItemStatusOpen},
		{MeetingID: meeting.ID, Title: "待确认任务", AssigneeAgentID: f.qa.ID, Priority: store.PriorityLow, Status: store.ActionItemStatusPendingConfirm},
		{MeetingID: meeting.ID, Title: "进行中任务", Priority: store.PriorityMedium, Status: store.ActionItemStatusInProgress},
		{MeetingID: meeting.ID, Title: "已完成任务", Priority: store.PriorityLow, Status: store.ActionItemStatusDone},
	}
	if err := a.store.CreateActionItems(context.Background(), items); err != nil {
		t.Fatalf("CreateActionItems: %v", err)
	}

	// 全部。
	rec = a.do(http.MethodGet, "/api/action-items", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list all status = %d: %s", rec.Code, rec.Body.String())
	}
	all := decodeBody[actionItemsResponse](t, rec)
	if len(all.ActionItems) != 5 {
		t.Fatalf("all action items len = %d, want 5", len(all.ActionItems))
	}

	// 按状态过滤。
	tests := []struct {
		status string
		want   int
	}{
		{status: store.ActionItemStatusOpen, want: 2},
		{status: store.ActionItemStatusPendingConfirm, want: 1},
		{status: store.ActionItemStatusInProgress, want: 1},
		{status: store.ActionItemStatusDone, want: 1},
	}
	for _, tc := range tests {
		t.Run(tc.status, func(t *testing.T) {
			rec := a.do(http.MethodGet, "/api/action-items?status="+tc.status, nil)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
			}
			resp := decodeBody[actionItemsResponse](t, rec)
			if len(resp.ActionItems) != tc.want {
				t.Fatalf("items len = %d, want %d", len(resp.ActionItems), tc.want)
			}
			for _, item := range resp.ActionItems {
				if item.Status != tc.status {
					t.Errorf("item status = %q, want %q", item.Status, tc.status)
				}
			}
		})
	}

	// 未知状态 → 400。
	assertErrorResponse(t, a.do(http.MethodGet, "/api/action-items?status=UNKNOWN", nil), http.StatusBadRequest, ErrorCodeBadRequest)
}
