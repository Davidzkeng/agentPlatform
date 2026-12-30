package api

import (
	"net/http"

	"agentplatform/internal/tools"
)

type toolTypesResponse struct {
	ToolTypes []tools.Descriptor `json:"toolTypes"`
}

func (s *server) handleListToolTypes(w http.ResponseWriter, _ *http.Request) {
	if s.deps.Tools == nil {
		writeError(w, http.StatusNotImplemented, ErrorCodeNotImplemented, "工具插件注册表尚未就绪")
		return
	}
	writeJSON(w, http.StatusOK, toolTypesResponse{ToolTypes: s.deps.Tools.List()})
}
