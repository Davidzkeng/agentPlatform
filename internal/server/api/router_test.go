package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"agentplatform/internal/llm"
	"agentplatform/internal/protocol"
	"agentplatform/internal/server/core"
	"agentplatform/internal/server/ws"
	"agentplatform/internal/store"
	"agentplatform/internal/tools"
	"agentplatform/internal/tools/plugins"
)

type testAPI struct {
	t      *testing.T
	router http.Handler
	store  *store.Store
	hub    *ws.Hub
	llm    llm.Client
	engine core.Engine
}

func newTestAPI(t *testing.T) *testAPI {
	t.Helper()
	return newTestAPIWith(t, nil)
}

func newTestAPIWith(t *testing.T, modify func(*Deps)) *testAPI {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open test store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.Migrate(context.Background()); err != nil {
		t.Fatalf("migrate test store: %v", err)
	}

	hub := ws.NewHub()
	llmClient := llm.NewMockClient()
	registry := tools.NewRegistry()
	if err := plugins.RegisterAll(registry, llmClient); err != nil {
		t.Fatalf("register tool plugins: %v", err)
	}
	deps := Deps{
		Store:  st,
		Hub:    hub,
		LLM:    llmClient,
		Engine: nil,
		Tools:  registry,
	}
	if modify != nil {
		modify(&deps)
	}
	return &testAPI{
		t:      t,
		router: NewRouter(deps),
		store:  deps.Store,
		hub:    deps.Hub,
		llm:    deps.LLM,
		engine: deps.Engine,
	}
}

func (a *testAPI) do(method, path string, body any) *httptest.ResponseRecorder {
	a.t.Helper()
	var reader io.Reader
	switch v := body.(type) {
	case nil:
	case string:
		reader = strings.NewReader(v)
	case []byte:
		reader = bytes.NewReader(v)
	default:
		data, err := json.Marshal(v)
		if err != nil {
			a.t.Fatalf("marshal request body: %v", err)
		}
		reader = bytes.NewReader(data)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	a.router.ServeHTTP(rec, req)
	return rec
}

func decodeBody[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode response body %q: %v", rec.Body.String(), err)
	}
	return out
}

func assertErrorResponse(t *testing.T, rec *httptest.ResponseRecorder, wantStatus int, wantCode string) errorEnvelope {
	t.Helper()
	if rec.Code != wantStatus {
		t.Fatalf("status = %d, want %d (body=%s)", rec.Code, wantStatus, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	env := decodeBody[errorEnvelope](t, rec)
	if env.Error.Code != wantCode {
		t.Errorf("error.code = %q, want %q", env.Error.Code, wantCode)
	}
	if strings.TrimSpace(env.Error.Message) == "" {
		t.Error("error.message should not be empty")
	}
	return env
}

func (a *testAPI) createAgent(name, role string) store.Agent {
	a.t.Helper()
	rec := a.do(http.MethodPost, "/api/agents", agentRequest{Name: name, Role: role, Responsibilities: role + "职责"})
	if rec.Code != http.StatusCreated {
		a.t.Fatalf("create agent %q status = %d: %s", name, rec.Code, rec.Body.String())
	}
	return decodeBody[store.Agent](a.t, rec)
}

func (a *testAPI) createEnvironment(name string) store.Environment {
	a.t.Helper()
	rec := a.do(http.MethodPost, "/api/environments", environmentRequest{Name: name})
	if rec.Code != http.StatusCreated {
		a.t.Fatalf("create environment %q status = %d: %s", name, rec.Code, rec.Body.String())
	}
	return decodeBody[store.Environment](a.t, rec)
}

func (a *testAPI) addMember(envID, agentID, roleInEnv string) store.EnvironmentMember {
	a.t.Helper()
	rec := a.do(http.MethodPost, "/api/environments/"+envID+"/agents", addMemberRequest{AgentID: agentID, RoleInEnv: roleInEnv})
	if rec.Code != http.StatusCreated {
		a.t.Fatalf("add member status = %d: %s", rec.Code, rec.Body.String())
	}
	return decodeBody[store.EnvironmentMember](a.t, rec)
}

func TestHealthz(t *testing.T) {
	a := newTestAPI(t)

	rec := a.do(http.MethodGet, "/healthz", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	body := decodeBody[struct {
		Status string `json:"status"`
	}](t, rec)
	if body.Status != "ok" {
		t.Errorf("status field = %q, want %q", body.Status, "ok")
	}
}

func TestCORSMiddleware(t *testing.T) {
	a := newTestAPI(t)

	rec := a.do(http.MethodGet, "/healthz", nil)
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Errorf("Access-Control-Allow-Origin = %q, want *", got)
	}
	if got := rec.Header().Get("Access-Control-Allow-Methods"); !strings.Contains(got, "POST") || !strings.Contains(got, "DELETE") {
		t.Errorf("Access-Control-Allow-Methods = %q", got)
	}
	if got := rec.Header().Get("Access-Control-Allow-Headers"); !strings.Contains(got, "Content-Type") {
		t.Errorf("Access-Control-Allow-Headers = %q", got)
	}

	rec = a.do(http.MethodOptions, "/api/agents", nil)
	if rec.Code != http.StatusNoContent {
		t.Errorf("OPTIONS status = %d, want 204", rec.Code)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Errorf("OPTIONS Access-Control-Allow-Origin = %q, want *", got)
	}
}

func TestNotFoundAndMethodNotAllowedReturnJSON(t *testing.T) {
	a := newTestAPI(t)

	assertErrorResponse(t, a.do(http.MethodGet, "/api/unknown", nil), http.StatusNotFound, ErrorCodeNotFound)
	assertErrorResponse(t, a.do(http.MethodPatch, "/api/agents", nil), http.StatusMethodNotAllowed, ErrorCodeBadRequest)
}

func TestWebSocketRouteThroughRouter(t *testing.T) {
	a := newTestAPI(t)
	srv := httptest.NewServer(a.router)
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial %s: %v", wsURL, err)
	}
	defer conn.Close()

	subscribe, err := json.Marshal(protocol.ClientMessage{Type: protocol.TypeSubscribe, MeetingID: "m-1"})
	if err != nil {
		t.Fatalf("marshal subscribe: %v", err)
	}
	if err := conn.WriteMessage(websocket.TextMessage, subscribe); err != nil {
		t.Fatalf("write subscribe: %v", err)
	}

	event := protocol.MeetingStatusEvent{Type: protocol.TypeMeetingStatus, MeetingID: "m-1", Status: store.MeetingStatusRunning}
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				a.hub.Broadcast("m-1", event)
			}
		}
	}()

	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, data, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read broadcast: %v", err)
	}
	var got protocol.MeetingStatusEvent
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("unmarshal broadcast: %v (%s)", err, data)
	}
	if got.Type != protocol.TypeMeetingStatus || got.MeetingID != "m-1" || got.Status != store.MeetingStatusRunning {
		t.Fatalf("broadcast mismatch: %+v", got)
	}
}
