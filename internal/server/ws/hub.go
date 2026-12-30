// Package ws 提供按会议订阅的 WebSocket 实时广播 Hub。
package ws

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"agentplatform/internal/protocol"
)

const (
	writeWait      = 10 * time.Second
	pongWait       = 60 * time.Second
	pingPeriod     = (pongWait * 9) / 10
	maxMessageSize = 4096
	sendBufferSize = 64
)

var upgrader = websocket.Upgrader{
	ReadBufferSize:  1024,
	WriteBufferSize: 1024,
	// MVP 本地开发允许所有来源。
	CheckOrigin: func(*http.Request) bool { return true },
}

// Hub 管理 WebSocket 连接与按 meetingId 的订阅关系，支持并发安全广播。
type Hub struct {
	mu            sync.RWMutex
	clients       map[*client]struct{}
	subscriptions map[string]map[*client]struct{}
}

// NewHub 创建空的 Hub。
func NewHub() *Hub {
	return &Hub{
		clients:       make(map[*client]struct{}),
		subscriptions: make(map[string]map[*client]struct{}),
	}
}

type client struct {
	hub       *Hub
	conn      *websocket.Conn
	send      chan []byte
	done      chan struct{}
	closeOnce sync.Once
}

func (c *client) close() {
	c.closeOnce.Do(func() {
		close(c.done)
		_ = c.conn.Close()
	})
}

// enqueue 非阻塞入队；慢客户端缓冲区满时丢弃消息，避免阻塞广播。
func (c *client) enqueue(data []byte) {
	select {
	case c.send <- data:
	default:
	}
}

// HandleWebSocket 升级 HTTP 连接并处理客户端订阅/取消订阅消息，直到连接关闭。
func (h *Hub) HandleWebSocket(w http.ResponseWriter, r *http.Request) {
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	c := &client{
		hub:  h,
		conn: conn,
		send: make(chan []byte, sendBufferSize),
		done: make(chan struct{}),
	}
	h.register(c)
	go c.writePump()
	c.readPump()
	h.remove(c)
}

// Broadcast 将事件序列化后发送给订阅了 meetingID 的全部连接。
// 并发安全；写操作由每个连接独立的写协程串行化；慢客户端不阻塞全局。
func (h *Hub) Broadcast(meetingID string, event any) {
	if meetingID == "" || event == nil {
		return
	}
	data, err := json.Marshal(event)
	if err != nil {
		return
	}

	h.mu.RLock()
	subs := h.subscriptions[meetingID]
	targets := make([]*client, 0, len(subs))
	for c := range subs {
		targets = append(targets, c)
	}
	h.mu.RUnlock()

	for _, c := range targets {
		c.enqueue(data)
	}
}

func (h *Hub) register(c *client) {
	h.mu.Lock()
	h.clients[c] = struct{}{}
	h.mu.Unlock()
}

func (h *Hub) remove(c *client) {
	h.mu.Lock()
	delete(h.clients, c)
	for meetingID, subs := range h.subscriptions {
		delete(subs, c)
		if len(subs) == 0 {
			delete(h.subscriptions, meetingID)
		}
	}
	h.mu.Unlock()
	c.close()
}

func (h *Hub) subscribe(c *client, meetingID string) {
	h.mu.Lock()
	subs := h.subscriptions[meetingID]
	if subs == nil {
		subs = make(map[*client]struct{})
		h.subscriptions[meetingID] = subs
	}
	subs[c] = struct{}{}
	h.mu.Unlock()
}

func (h *Hub) unsubscribe(c *client, meetingID string) {
	h.mu.Lock()
	if subs := h.subscriptions[meetingID]; subs != nil {
		delete(subs, c)
		if len(subs) == 0 {
			delete(h.subscriptions, meetingID)
		}
	}
	h.mu.Unlock()
}

func (c *client) readPump() {
	defer c.close()
	c.conn.SetReadLimit(maxMessageSize)
	_ = c.conn.SetReadDeadline(time.Now().Add(pongWait))
	c.conn.SetPongHandler(func(string) error {
		return c.conn.SetReadDeadline(time.Now().Add(pongWait))
	})

	for {
		_, data, err := c.conn.ReadMessage()
		if err != nil {
			return
		}
		c.handleMessage(data)
	}
}

func (c *client) writePump() {
	ticker := time.NewTicker(pingPeriod)
	defer ticker.Stop()

	for {
		select {
		case data := <-c.send:
			_ = c.conn.SetWriteDeadline(time.Now().Add(writeWait))
			if err := c.conn.WriteMessage(websocket.TextMessage, data); err != nil {
				c.close()
				return
			}
		case <-ticker.C:
			_ = c.conn.SetWriteDeadline(time.Now().Add(writeWait))
			if err := c.conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				c.close()
				return
			}
		case <-c.done:
			return
		}
	}
}

func (c *client) handleMessage(data []byte) {
	var msg protocol.ClientMessage
	if err := json.Unmarshal(data, &msg); err != nil {
		c.sendError("", "消息格式非法")
		return
	}
	meetingID := strings.TrimSpace(msg.MeetingID)
	switch msg.Type {
	case protocol.TypeSubscribe:
		if meetingID == "" {
			c.sendError("", "缺少 meetingId")
			return
		}
		c.hub.subscribe(c, meetingID)
	case protocol.TypeUnsubscribe:
		if meetingID == "" {
			c.sendError("", "缺少 meetingId")
			return
		}
		c.hub.unsubscribe(c, meetingID)
	default:
		c.sendError(meetingID, "不支持的消息类型")
	}
}

func (c *client) sendError(meetingID, message string) {
	data, err := json.Marshal(protocol.ErrorEvent{
		Type:      protocol.TypeError,
		MeetingID: meetingID,
		Message:   message,
	})
	if err != nil {
		return
	}
	c.enqueue(data)
}
