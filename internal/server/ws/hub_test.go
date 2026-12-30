package ws

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"agentplatform/internal/protocol"
	"agentplatform/internal/store"
)

func newWSTestServer(t *testing.T) (*Hub, string) {
	t.Helper()
	hub := NewHub()
	mux := http.NewServeMux()
	mux.HandleFunc("/ws", hub.HandleWebSocket)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"
	return hub, wsURL
}

func dialWS(t *testing.T, wsURL string) *websocket.Conn {
	t.Helper()
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial %s: %v", wsURL, err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func writeJSONMessage(t *testing.T, conn *websocket.Conn, v any) {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal client message: %v", err)
	}
	if err := conn.WriteMessage(websocket.TextMessage, data); err != nil {
		t.Fatalf("write message: %v", err)
	}
}

func waitForCondition(t *testing.T, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func (h *Hub) subscriberCount(meetingID string) int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.subscriptions[meetingID])
}

func (h *Hub) clientCount() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.clients)
}

func readEvent(t *testing.T, conn *websocket.Conn) []byte {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, data, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read message: %v", err)
	}
	return data
}

func TestSubscribeReceivesBroadcast(t *testing.T) {
	hub, wsURL := newWSTestServer(t)
	conn := dialWS(t, wsURL)

	writeJSONMessage(t, conn, protocol.ClientMessage{Type: protocol.TypeSubscribe, MeetingID: "m-1"})
	waitForCondition(t, "subscription to m-1", func() bool { return hub.subscriberCount("m-1") == 1 })

	event := protocol.MeetingStatusEvent{
		Type:            protocol.TypeMeetingStatus,
		MeetingID:       "m-1",
		Status:          store.MeetingStatusRunning,
		CurrentPhaseKey: "frame",
	}
	hub.Broadcast("m-1", event)

	data := readEvent(t, conn)
	var got protocol.MeetingStatusEvent
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("unmarshal event: %v (%s)", err, data)
	}
	if got.Type != protocol.TypeMeetingStatus || got.MeetingID != "m-1" ||
		got.Status != store.MeetingStatusRunning || got.CurrentPhaseKey != "frame" {
		t.Fatalf("received event mismatch: %+v", got)
	}
}

func TestUnsubscribeStopsBroadcast(t *testing.T) {
	hub, wsURL := newWSTestServer(t)
	conn := dialWS(t, wsURL)

	writeJSONMessage(t, conn, protocol.ClientMessage{Type: protocol.TypeSubscribe, MeetingID: "m-1"})
	waitForCondition(t, "subscription to m-1", func() bool { return hub.subscriberCount("m-1") == 1 })

	first := protocol.MeetingPhaseEvent{
		Type: protocol.TypeMeetingPhase, MeetingID: "m-1", PhaseKey: "frame", PhaseIndex: 0,
		PhaseName: "目标与约束", Status: store.PhaseStatusRunning,
	}
	hub.Broadcast("m-1", first)
	data := readEvent(t, conn)
	var got protocol.MeetingPhaseEvent
	if err := json.Unmarshal(data, &got); err != nil || got.Type != protocol.TypeMeetingPhase {
		t.Fatalf("unexpected first event: %s (err=%v)", data, err)
	}

	writeJSONMessage(t, conn, protocol.ClientMessage{Type: protocol.TypeUnsubscribe, MeetingID: "m-1"})
	waitForCondition(t, "unsubscribe from m-1", func() bool { return hub.subscriberCount("m-1") == 0 })

	hub.Broadcast("m-1", protocol.ErrorEvent{Type: protocol.TypeError, MeetingID: "m-1", Message: "should not receive"})

	_ = conn.SetReadDeadline(time.Now().Add(250 * time.Millisecond))
	if _, data, err := conn.ReadMessage(); err == nil {
		t.Fatalf("received message after unsubscribe: %s", data)
	}
}

func TestBroadcastOnlyToSubscribedMeeting(t *testing.T) {
	hub, wsURL := newWSTestServer(t)
	conn1 := dialWS(t, wsURL)
	conn2 := dialWS(t, wsURL)

	writeJSONMessage(t, conn1, protocol.ClientMessage{Type: protocol.TypeSubscribe, MeetingID: "m-1"})
	writeJSONMessage(t, conn2, protocol.ClientMessage{Type: protocol.TypeSubscribe, MeetingID: "m-2"})
	waitForCondition(t, "subscriptions", func() bool {
		return hub.subscriberCount("m-1") == 1 && hub.subscriberCount("m-2") == 1
	})

	event := protocol.MessageDeltaEvent{
		Type: protocol.TypeMessageDelta, MeetingID: "m-1", MessageID: "msg-1", AgentID: "a-1",
		PhaseKey: "frame", PhaseIndex: 0, Round: 1, Delta: "增量",
	}
	hub.Broadcast("m-1", event)

	data := readEvent(t, conn1)
	var got protocol.MessageDeltaEvent
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.Type != protocol.TypeMessageDelta || got.Delta != "增量" || got.Round != 1 {
		t.Fatalf("conn1 event mismatch: %+v", got)
	}

	_ = conn2.SetReadDeadline(time.Now().Add(250 * time.Millisecond))
	if _, data, err := conn2.ReadMessage(); err == nil {
		t.Fatalf("conn2 subscribed to m-2 should not receive m-1 event: %s", data)
	}
}

func TestClientErrorMessages(t *testing.T) {
	hub, wsURL := newWSTestServer(t)
	conn := dialWS(t, wsURL)

	// 缺失 meetingId 的 subscribe 返回 error 事件。
	writeJSONMessage(t, conn, protocol.ClientMessage{Type: protocol.TypeSubscribe})
	data := readEvent(t, conn)
	var errEvent protocol.ErrorEvent
	if err := json.Unmarshal(data, &errEvent); err != nil {
		t.Fatalf("unmarshal error event: %v (%s)", err, data)
	}
	if errEvent.Type != protocol.TypeError || strings.TrimSpace(errEvent.Message) == "" {
		t.Fatalf("error event mismatch: %+v", errEvent)
	}
	if hub.subscriberCount("") != 0 {
		t.Fatal("empty meetingId should not create subscription")
	}

	// 非法 JSON 返回 error 事件。
	if err := conn.WriteMessage(websocket.TextMessage, []byte("not-json")); err != nil {
		t.Fatalf("write malformed message: %v", err)
	}
	data = readEvent(t, conn)
	if err := json.Unmarshal(data, &errEvent); err != nil || errEvent.Type != protocol.TypeError {
		t.Fatalf("expected error event for malformed JSON: %s (err=%v)", data, err)
	}

	// 未知类型返回 error 事件。
	writeJSONMessage(t, conn, protocol.ClientMessage{Type: "unknown", MeetingID: "m-1"})
	data = readEvent(t, conn)
	if err := json.Unmarshal(data, &errEvent); err != nil || errEvent.Type != protocol.TypeError || errEvent.MeetingID != "m-1" {
		t.Fatalf("expected error event for unknown type: %s (err=%v)", data, err)
	}
}

func TestDisconnectCleansUpSubscriptions(t *testing.T) {
	hub, wsURL := newWSTestServer(t)
	conn := dialWS(t, wsURL)

	writeJSONMessage(t, conn, protocol.ClientMessage{Type: protocol.TypeSubscribe, MeetingID: "m-1"})
	waitForCondition(t, "subscription", func() bool {
		return hub.subscriberCount("m-1") == 1 && hub.clientCount() == 1
	})

	if err := conn.Close(); err != nil {
		t.Fatalf("close conn: %v", err)
	}
	waitForCondition(t, "cleanup after disconnect", func() bool {
		return hub.subscriberCount("m-1") == 0 && hub.clientCount() == 0
	})

	// 断开后广播不应 panic。
	hub.Broadcast("m-1", protocol.ErrorEvent{Type: protocol.TypeError, MeetingID: "m-1", Message: "after disconnect"})
}

func TestConcurrentBroadcast(t *testing.T) {
	hub, wsURL := newWSTestServer(t)
	const readers = 2
	conns := make([]*websocket.Conn, 0, readers)
	for i := 0; i < readers; i++ {
		conn := dialWS(t, wsURL)
		writeJSONMessage(t, conn, protocol.ClientMessage{Type: protocol.TypeSubscribe, MeetingID: "m-1"})
		conns = append(conns, conn)
	}
	waitForCondition(t, "all subscriptions", func() bool { return hub.subscriberCount("m-1") == readers })

	stop := make(chan struct{})
	var received int64
	var readerWG sync.WaitGroup
	for _, conn := range conns {
		readerWG.Add(1)
		go func(c *websocket.Conn) {
			defer readerWG.Done()
			for {
				_ = c.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
				_, _, err := c.ReadMessage()
				if err != nil {
					select {
					case <-stop:
						return
					default:
						if ne, ok := err.(interface{ Timeout() bool }); ok && ne.Timeout() {
							continue
						}
						return
					}
				}
				atomic.AddInt64(&received, 1)
			}
		}(conn)
	}

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 30; i++ {
				hub.Broadcast("m-1", protocol.ErrorEvent{
					Type: protocol.TypeError, MeetingID: "m-1", Message: "concurrent",
				})
				hub.Broadcast("other-meeting", protocol.ErrorEvent{
					Type: protocol.TypeError, MeetingID: "other-meeting", Message: "ignored",
				})
			}
		}(g)
	}
	wg.Wait()

	deadline := time.Now().Add(2 * time.Second)
	for atomic.LoadInt64(&received) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	close(stop)
	for _, conn := range conns {
		_ = conn.Close()
	}
	readerWG.Wait()

	if atomic.LoadInt64(&received) == 0 {
		t.Fatal("readers did not receive any broadcast")
	}
	waitForCondition(t, "cleanup after concurrent test", func() bool { return hub.clientCount() == 0 })
}
