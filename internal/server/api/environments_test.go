package api

import (
	"net/http"
	"strings"
	"testing"

	"agentplatform/internal/store"
)

func TestEnvironmentsCRUDAndMembers(t *testing.T) {
	a := newTestAPI(t)

	// 空列表。
	rec := a.do(http.MethodGet, "/api/environments", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"environments":[]`) {
		t.Fatalf("empty environments response = %d %s", rec.Code, rec.Body.String())
	}

	// 校验名称必填。
	assertErrorResponse(t, a.do(http.MethodPost, "/api/environments", map[string]any{"name": " "}), http.StatusBadRequest, ErrorCodeBadRequest)
	assertErrorResponse(t, a.do(http.MethodPost, "/api/environments", "{bad"), http.StatusBadRequest, ErrorCodeBadRequest)

	// 创建。
	rec = a.do(http.MethodPost, "/api/environments", map[string]any{"name": "产品周会", "description": "每周同步"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create env status = %d: %s", rec.Code, rec.Body.String())
	}
	env := decodeBody[store.Environment](t, rec)
	if env.ID == "" || env.Name != "产品周会" || env.Description != "每周同步" {
		t.Fatalf("created env mismatch: %+v", env)
	}

	// 列表。
	list := decodeBody[environmentsResponse](t, a.do(http.MethodGet, "/api/environments", nil))
	if len(list.Environments) != 1 || list.Environments[0].ID != env.ID {
		t.Fatalf("environments list mismatch: %+v", list.Environments)
	}

	// 详情（无成员/无会议时为 []）。
	rec = a.do(http.MethodGet, "/api/environments/"+env.ID, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get env status = %d: %s", rec.Code, rec.Body.String())
	}
	detail := decodeBody[environmentDetailResponse](t, rec)
	if detail.Environment.ID != env.ID || len(detail.Members) != 0 || len(detail.Meetings) != 0 {
		t.Fatalf("empty env detail mismatch: %+v", detail)
	}
	if !strings.Contains(rec.Body.String(), `"members":[]`) || !strings.Contains(rec.Body.String(), `"meetings":[]`) {
		t.Errorf("empty arrays should marshal as []: %s", rec.Body.String())
	}

	// 更新。
	assertErrorResponse(t, a.do(http.MethodPut, "/api/environments/"+env.ID, map[string]any{"name": ""}), http.StatusBadRequest, ErrorCodeBadRequest)
	rec = a.do(http.MethodPut, "/api/environments/"+env.ID, map[string]any{"name": "产品周会（改）", "description": "新的描述"})
	if rec.Code != http.StatusOK {
		t.Fatalf("update env status = %d: %s", rec.Code, rec.Body.String())
	}
	updated := decodeBody[store.Environment](t, rec)
	if updated.ID != env.ID || updated.Name != "产品周会（改）" || updated.Description != "新的描述" {
		t.Fatalf("updated env mismatch: %+v", updated)
	}

	// 成员添加：默认 roleInEnv 取 Agent.Role。
	pm := a.createAgent("产品经理", "产品经理")
	dev := a.createAgent("研发负责人", "研发负责人")
	member := a.addMember(env.ID, pm.ID, "")
	if member.EnvironmentID != env.ID || member.AgentID != pm.ID || member.RoleInEnv != "产品经理" || member.Agent == nil {
		t.Fatalf("member default role mismatch: %+v", member)
	}
	member2 := a.addMember(env.ID, dev.ID, "技术负责人")
	if member2.RoleInEnv != "技术负责人" {
		t.Fatalf("member custom role mismatch: %+v", member2)
	}

	// 成员校验。
	assertErrorResponse(t, a.do(http.MethodPost, "/api/environments/"+env.ID+"/agents", map[string]any{}), http.StatusBadRequest, ErrorCodeBadRequest)
	assertErrorResponse(t, a.do(http.MethodPost, "/api/environments/"+env.ID+"/agents", map[string]any{"agentId": "not-exist"}), http.StatusNotFound, ErrorCodeNotFound)
	assertErrorResponse(t, a.do(http.MethodPost, "/api/environments/not-exist/agents", map[string]any{"agentId": pm.ID}), http.StatusNotFound, ErrorCodeNotFound)

	// 详情包含成员及 Agent 详情。
	rec = a.do(http.MethodGet, "/api/environments/"+env.ID, nil)
	detail = decodeBody[environmentDetailResponse](t, rec)
	if len(detail.Members) != 2 {
		t.Fatalf("members len = %d, want 2", len(detail.Members))
	}
	for _, m := range detail.Members {
		if m.Agent == nil || m.Agent.ID != m.AgentID {
			t.Errorf("member should include agent details: %+v", m)
		}
	}

	// 移除成员。
	rec = a.do(http.MethodDelete, "/api/environments/"+env.ID+"/agents/"+pm.ID, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("remove member status = %d: %s", rec.Code, rec.Body.String())
	}
	assertErrorResponse(t, a.do(http.MethodDelete, "/api/environments/"+env.ID+"/agents/"+pm.ID, nil), http.StatusNotFound, ErrorCodeNotFound)

	rec = a.do(http.MethodGet, "/api/environments/"+env.ID, nil)
	detail = decodeBody[environmentDetailResponse](t, rec)
	if len(detail.Members) != 1 || detail.Members[0].AgentID != dev.ID {
		t.Fatalf("member after removal mismatch: %+v", detail.Members)
	}

	// 删除环境。
	rec = a.do(http.MethodDelete, "/api/environments/"+env.ID, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete env status = %d: %s", rec.Code, rec.Body.String())
	}
	assertErrorResponse(t, a.do(http.MethodGet, "/api/environments/"+env.ID, nil), http.StatusNotFound, ErrorCodeNotFound)
	assertErrorResponse(t, a.do(http.MethodDelete, "/api/environments/"+env.ID, nil), http.StatusNotFound, ErrorCodeNotFound)
	assertErrorResponse(t, a.do(http.MethodPut, "/api/environments/"+env.ID, map[string]any{"name": "x"}), http.StatusNotFound, ErrorCodeNotFound)
	assertErrorResponse(t, a.do(http.MethodGet, "/api/environments/not-exist/meetings", nil), http.StatusNotFound, ErrorCodeNotFound)
}
