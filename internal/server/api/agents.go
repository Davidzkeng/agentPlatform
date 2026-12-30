package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"agentplatform/internal/store"
)

func (s *server) handleListAgents(w http.ResponseWriter, r *http.Request) {
	agents, err := s.deps.Store.ListAgents(r.Context())
	if err != nil {
		writeInternalError(w)
		return
	}
	if agents == nil {
		agents = []store.Agent{}
	}
	writeJSON(w, http.StatusOK, agentsResponse{Agents: agents})
}

func (s *server) handleCreateAgent(w http.ResponseWriter, r *http.Request) {
	var req agentRequest
	if err := decodeJSON(r, &req); err != nil {
		writeBadRequest(w, "请求体格式错误")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.Role = strings.TrimSpace(req.Role)
	if req.Name == "" || req.Role == "" {
		writeBadRequest(w, "请填写名称与角色")
		return
	}
	toolType, toolConfig, ok := s.validateAgentTool(w, req.ToolType, req.ToolConfig)
	if !ok {
		return
	}

	agent := &store.Agent{
		Name:             req.Name,
		Role:             req.Role,
		Responsibilities: req.Responsibilities,
		SystemPrompt:     req.SystemPrompt,
		Model:            strings.TrimSpace(req.Model),
		Temperature:      req.Temperature,
		ToolType:         toolType,
		ToolConfig:       toolConfig,
	}
	if err := s.deps.Store.CreateAgent(r.Context(), agent); err != nil {
		writeInternalError(w)
		return
	}
	writeJSON(w, http.StatusCreated, agent)
}

func (s *server) handleGetAgent(w http.ResponseWriter, r *http.Request) {
	agent, err := s.deps.Store.GetAgent(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeStoreError(w, err, "资源不存在或已删除")
		return
	}
	writeJSON(w, http.StatusOK, agent)
}

func (s *server) handleUpdateAgent(w http.ResponseWriter, r *http.Request) {
	var req agentRequest
	if err := decodeJSON(r, &req); err != nil {
		writeBadRequest(w, "请求体格式错误")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.Role = strings.TrimSpace(req.Role)
	if req.Name == "" || req.Role == "" {
		writeBadRequest(w, "请填写名称与角色")
		return
	}
	toolType, toolConfig, ok := s.validateAgentTool(w, req.ToolType, req.ToolConfig)
	if !ok {
		return
	}

	agent, err := s.deps.Store.GetAgent(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeStoreError(w, err, "资源不存在或已删除")
		return
	}
	agent.Name = req.Name
	agent.Role = req.Role
	agent.Responsibilities = req.Responsibilities
	agent.SystemPrompt = req.SystemPrompt
	agent.Model = strings.TrimSpace(req.Model)
	agent.Temperature = req.Temperature
	agent.ToolType = toolType
	agent.ToolConfig = toolConfig
	if err := s.deps.Store.UpdateAgent(r.Context(), agent); err != nil {
		writeStoreError(w, err, "资源不存在或已删除")
		return
	}
	writeJSON(w, http.StatusOK, agent)
}

func (s *server) handleDeleteAgent(w http.ResponseWriter, r *http.Request) {
	if err := s.deps.Store.DeleteAgent(r.Context(), chi.URLParam(r, "id")); err != nil {
		writeStoreError(w, err, "资源不存在或已删除")
		return
	}
	writeNoContent(w)
}

// validateAgentTool 校验并规范化 Agent 的 toolType/toolConfig；失败时写出错误响应并返回 false。
func (s *server) validateAgentTool(w http.ResponseWriter, toolType string, rawConfig json.RawMessage) (string, json.RawMessage, bool) {
	normalizedType, normalizedConfig, status, message := s.resolveAgentTool(toolType, rawConfig)
	if status != 0 {
		code := ErrorCodeBadRequest
		if status == http.StatusNotImplemented {
			code = ErrorCodeNotImplemented
		}
		writeError(w, status, code, message)
		return "", nil, false
	}
	return normalizedType, normalizedConfig, true
}

func (s *server) resolveAgentTool(toolType string, rawConfig json.RawMessage) (string, json.RawMessage, int, string) {
	normalizedType := strings.TrimSpace(toolType)
	if normalizedType == "" {
		normalizedType = "llm"
	}
	raw := bytes.TrimSpace(rawConfig)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		raw = json.RawMessage("{}")
	}
	if s.deps.Tools != nil {
		normalizedConfig, err := s.deps.Tools.ValidateConfig(normalizedType, raw)
		if err != nil {
			return "", nil, http.StatusBadRequest, err.Error()
		}
		return normalizedType, normalizedConfig, 0, ""
	}
	// 未注入工具注册表时仅允许默认 llm + 空配置，其余统一返回 501。
	if normalizedType != "llm" {
		return "", nil, http.StatusNotImplemented, "工具插件注册表尚未就绪，仅支持 llm 工具类型"
	}
	var compacted bytes.Buffer
	if err := json.Compact(&compacted, raw); err != nil || compacted.String() != "{}" {
		return "", nil, http.StatusNotImplemented, "工具插件注册表尚未就绪，llm 工具仅支持空配置"
	}
	return normalizedType, json.RawMessage("{}"), 0, ""
}
