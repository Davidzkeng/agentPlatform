package api

import (
	"net/http"
	"strings"

	"agentplatform/internal/store"
)

func (s *server) handleListActionItems(w http.ResponseWriter, r *http.Request) {
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	if status != "" && !validActionItemStatus(status) {
		writeBadRequest(w, "不支持的任务状态")
		return
	}

	items, err := s.deps.Store.ListActionItemsByStatus(r.Context(), status)
	if err != nil {
		writeInternalError(w)
		return
	}
	if items == nil {
		items = []store.ActionItem{}
	}
	writeJSON(w, http.StatusOK, actionItemsResponse{ActionItems: items})
}

func validActionItemStatus(status string) bool {
	switch status {
	case store.ActionItemStatusPendingConfirm, store.ActionItemStatusOpen,
		store.ActionItemStatusInProgress, store.ActionItemStatusDone:
		return true
	default:
		return false
	}
}
