package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"agentplatform/internal/llm"
	"agentplatform/internal/server/core"
	"agentplatform/internal/server/ws"
	"agentplatform/internal/store"
	"agentplatform/internal/tools"
)

// 统一错误码。
const (
	ErrorCodeBadRequest     = "BAD_REQUEST"
	ErrorCodeNotFound       = "NOT_FOUND"
	ErrorCodeConflict       = "CONFLICT"
	ErrorCodeInternal       = "INTERNAL"
	ErrorCodeNotImplemented = "NOT_IMPLEMENTED"
)

// Deps 是 REST API 的依赖集合。
type Deps struct {
	Store  *store.Store
	Hub    *ws.Hub
	LLM    llm.Client
	Engine core.Engine     // P3 中主程序传 nil；nil 时 start/stop/confirm/retry-summary 返回 501
	Tools  *tools.Registry // 工具插件注册表；nil 时 /api/tool-types 返回 501
}

type server struct {
	deps Deps
}

// NewRouter 创建并返回服务端 HTTP 路由。
func NewRouter(deps Deps) http.Handler {
	s := &server{deps: deps}
	r := chi.NewRouter()

	r.Use(corsMiddleware)
	r.NotFound(func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, ErrorCodeNotFound, "资源不存在或已删除")
	})
	r.MethodNotAllowed(func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusMethodNotAllowed, ErrorCodeBadRequest, "不支持的请求方法")
	})

	r.Get("/healthz", handleHealthz)
	r.Get("/ws", s.handleWebSocket)

	r.Route("/api", func(r chi.Router) {
		r.Get("/tool-types", s.handleListToolTypes)

		r.Get("/agents", s.handleListAgents)
		r.Post("/agents", s.handleCreateAgent)
		r.Get("/agents/{id}", s.handleGetAgent)
		r.Put("/agents/{id}", s.handleUpdateAgent)
		r.Delete("/agents/{id}", s.handleDeleteAgent)

		r.Get("/environments", s.handleListEnvironments)
		r.Post("/environments", s.handleCreateEnvironment)
		r.Get("/environments/{id}", s.handleGetEnvironment)
		r.Put("/environments/{id}", s.handleUpdateEnvironment)
		r.Delete("/environments/{id}", s.handleDeleteEnvironment)
		r.Post("/environments/{id}/agents", s.handleAddEnvironmentMember)
		r.Delete("/environments/{id}/agents/{agentId}", s.handleRemoveEnvironmentMember)
		r.Get("/environments/{id}/meetings", s.handleListEnvironmentMeetings)
		r.Post("/environments/{id}/meetings", s.handleCreateMeeting)

		r.Get("/meetings/{id}", s.handleGetMeeting)
		r.Delete("/meetings/{id}", s.handleDeleteMeeting)
		r.Get("/meetings/{id}/export", s.handleExportMeeting)
		r.Post("/meetings/{id}/start", s.handleStartMeeting)
		r.Post("/meetings/{id}/stop", s.handleStopMeeting)
		r.Post("/meetings/{id}/confirm", s.handleConfirmMeeting)
		r.Post("/meetings/{id}/retry-summary", s.handleRetrySummary)

		r.Get("/action-items", s.handleListActionItems)
	})

	return r
}

func (s *server) handleWebSocket(w http.ResponseWriter, r *http.Request) {
	if s.deps.Hub == nil {
		writeError(w, http.StatusNotImplemented, ErrorCodeNotImplemented, "实时通道尚未就绪")
		return
	}
	s.deps.Hub.HandleWebSocket(w, r)
}

func corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func handleHealthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeNoContent(w http.ResponseWriter) {
	w.WriteHeader(http.StatusNoContent)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, errorEnvelope{Error: errorBody{Code: code, Message: message}})
}

func writeBadRequest(w http.ResponseWriter, message string) {
	writeError(w, http.StatusBadRequest, ErrorCodeBadRequest, message)
}

func writeInternalError(w http.ResponseWriter) {
	writeError(w, http.StatusInternalServerError, ErrorCodeInternal, "服务器内部错误")
}

func writeStoreError(w http.ResponseWriter, err error, notFoundMessage string) {
	if errors.Is(err, sql.ErrNoRows) {
		if notFoundMessage == "" {
			notFoundMessage = "资源不存在或已删除"
		}
		writeError(w, http.StatusNotFound, ErrorCodeNotFound, notFoundMessage)
		return
	}
	writeInternalError(w)
}

func writeEngineError(w http.ResponseWriter, err error) {
	message := err.Error()
	lower := strings.ToLower(message)
	switch {
	case errors.Is(err, sql.ErrNoRows),
		strings.Contains(message, "不存在"),
		strings.Contains(lower, "not found"):
		writeError(w, http.StatusNotFound, ErrorCodeNotFound, message)
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		writeError(w, http.StatusConflict, ErrorCodeConflict, message)
	case strings.Contains(message, "状态"),
		strings.Contains(message, "不允许"),
		strings.Contains(message, "冲突"),
		strings.Contains(message, "进行中"),
		strings.Contains(message, "尚未"),
		strings.Contains(message, "重复"),
		strings.Contains(message, "无法"),
		strings.Contains(lower, "conflict"),
		strings.Contains(lower, "already"):
		writeError(w, http.StatusConflict, ErrorCodeConflict, message)
	case strings.Contains(message, "无效"),
		strings.Contains(message, "非法"),
		strings.Contains(message, "必须"),
		strings.Contains(message, "参数"),
		strings.Contains(lower, "invalid"),
		strings.Contains(lower, "bad request"):
		writeError(w, http.StatusBadRequest, ErrorCodeBadRequest, message)
	default:
		if message == "" {
			message = "服务器内部错误"
		}
		writeError(w, http.StatusInternalServerError, ErrorCodeInternal, message)
	}
}

func decodeJSON(r *http.Request, dst any) error {
	if r.Body == nil {
		return io.EOF
	}
	return json.NewDecoder(r.Body).Decode(dst)
}

// decodeOptionalJSON 允许空请求体（如 confirm 不携带编辑内容）。
func decodeOptionalJSON(r *http.Request, dst any) error {
	if r.Body == nil {
		return nil
	}
	err := json.NewDecoder(r.Body).Decode(dst)
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}
