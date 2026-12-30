package api

import (
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"agentplatform/internal/store"
)

func (s *server) handleListEnvironments(w http.ResponseWriter, r *http.Request) {
	envs, err := s.deps.Store.ListEnvironments(r.Context())
	if err != nil {
		writeInternalError(w)
		return
	}
	if envs == nil {
		envs = []store.Environment{}
	}
	writeJSON(w, http.StatusOK, environmentsResponse{Environments: envs})
}

func (s *server) handleCreateEnvironment(w http.ResponseWriter, r *http.Request) {
	var req environmentRequest
	if err := decodeJSON(r, &req); err != nil {
		writeBadRequest(w, "请求体格式错误")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		writeBadRequest(w, "请填写环境名称")
		return
	}

	env := &store.Environment{
		Name:        req.Name,
		Description: req.Description,
	}
	if err := s.deps.Store.CreateEnvironment(r.Context(), env); err != nil {
		writeInternalError(w)
		return
	}
	writeJSON(w, http.StatusCreated, env)
}

func (s *server) handleGetEnvironment(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	envID := chi.URLParam(r, "id")

	env, err := s.deps.Store.GetEnvironment(ctx, envID)
	if err != nil {
		writeStoreError(w, err, "环境不存在或已删除")
		return
	}
	members, err := s.deps.Store.ListEnvironmentMembers(ctx, envID)
	if err != nil {
		writeInternalError(w)
		return
	}
	meetings, err := s.deps.Store.ListMeetingsByEnvironment(ctx, envID)
	if err != nil {
		writeInternalError(w)
		return
	}
	if members == nil {
		members = []store.EnvironmentMember{}
	}
	if meetings == nil {
		meetings = []store.Meeting{}
	}
	for i := range meetings {
		normalizeMeeting(&meetings[i])
	}

	writeJSON(w, http.StatusOK, environmentDetailResponse{
		Environment: *env,
		Members:     members,
		Meetings:    meetings,
	})
}

func (s *server) handleUpdateEnvironment(w http.ResponseWriter, r *http.Request) {
	var req environmentRequest
	if err := decodeJSON(r, &req); err != nil {
		writeBadRequest(w, "请求体格式错误")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		writeBadRequest(w, "请填写环境名称")
		return
	}

	env, err := s.deps.Store.GetEnvironment(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeStoreError(w, err, "环境不存在或已删除")
		return
	}
	env.Name = req.Name
	env.Description = req.Description
	if err := s.deps.Store.UpdateEnvironment(r.Context(), env); err != nil {
		writeStoreError(w, err, "环境不存在或已删除")
		return
	}
	writeJSON(w, http.StatusOK, env)
}

func (s *server) handleDeleteEnvironment(w http.ResponseWriter, r *http.Request) {
	if err := s.deps.Store.DeleteEnvironment(r.Context(), chi.URLParam(r, "id")); err != nil {
		writeStoreError(w, err, "环境不存在或已删除")
		return
	}
	writeNoContent(w)
}

func (s *server) handleAddEnvironmentMember(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	envID := chi.URLParam(r, "id")

	var req addMemberRequest
	if err := decodeJSON(r, &req); err != nil {
		writeBadRequest(w, "请求体格式错误")
		return
	}
	req.AgentID = strings.TrimSpace(req.AgentID)
	if req.AgentID == "" {
		writeBadRequest(w, "请选择要添加的 Agent")
		return
	}

	if _, err := s.deps.Store.GetEnvironment(ctx, envID); err != nil {
		writeStoreError(w, err, "环境不存在或已删除")
		return
	}
	agent, err := s.deps.Store.GetAgent(ctx, req.AgentID)
	if err != nil {
		writeStoreError(w, err, "资源不存在或已删除")
		return
	}

	member := &store.EnvironmentMember{
		EnvironmentID: envID,
		AgentID:       req.AgentID,
		RoleInEnv:     strings.TrimSpace(req.RoleInEnv),
	}
	if err := s.deps.Store.AddEnvironmentMember(ctx, member); err != nil {
		writeStoreError(w, err, "资源不存在或已删除")
		return
	}
	member.Agent = agent
	writeJSON(w, http.StatusCreated, member)
}

func (s *server) handleRemoveEnvironmentMember(w http.ResponseWriter, r *http.Request) {
	if err := s.deps.Store.RemoveEnvironmentMember(r.Context(), chi.URLParam(r, "id"), chi.URLParam(r, "agentId")); err != nil {
		writeStoreError(w, err, "资源不存在或已删除")
		return
	}
	writeNoContent(w)
}
