package hub

import (
	"context"
	"encoding/json"
	"log"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/redis/go-redis/v9"
)

const channel = "vms:events"

type Event struct {
	Type      string      `json:"type"`
	Zone      string      `json:"zone"`
	Payload   interface{} `json:"payload"`
	Timestamp time.Time   `json:"timestamp"`
}

// Hub 本地 WebSocket 连接池 + Redis Pub/Sub 跨实例广播
type Hub struct {
	mu       sync.RWMutex
	clients  map[*websocket.Conn]bool
	redis    *redis.Client
	instance string
}

func New(rdb *redis.Client, instance string) *Hub {
	return &Hub{clients: make(map[*websocket.Conn]bool), redis: rdb, instance: instance}
}

func (h *Hub) Register(conn *websocket.Conn) {
	h.mu.Lock(); h.clients[conn] = true; h.mu.Unlock()
}
func (h *Hub) Unregister(conn *websocket.Conn) {
	h.mu.Lock(); delete(h.clients, conn); conn.Close(); h.mu.Unlock()
}

// Publish 发布事件到 Redis（所有实例都会收到）
func (h *Hub) Publish(ctx context.Context, ev Event) error {
	ev.Timestamp = time.Now()
	b, err := json.Marshal(ev)
	if err != nil { return err }
	return h.redis.Publish(ctx, channel, b).Err()
}

// BroadcastLocal 广播到本地 WebSocket 客户端
func (h *Hub) BroadcastLocal(ev Event) {
	b, err := json.Marshal(ev)
	if err != nil { return }
	h.mu.RLock()
	defer h.mu.RUnlock()
	for conn := range h.clients {
		_ = conn.SetWriteDeadline(time.Now().Add(5*time.Second))
		if err := conn.WriteMessage(websocket.TextMessage, b); err != nil {
			go h.Unregister(conn)
		}
	}
}

// StartSubscriber 订阅 Redis 频道，收到事件广播到本地
func (h *Hub) StartSubscriber(ctx context.Context) {
	pubsub := h.redis.Subscribe(ctx, channel)
	go func() {
		defer pubsub.Close()
		for {
			msg, err := pubsub.ReceiveMessage(ctx)
			if err != nil {
				log.Printf("pubsub receive: %v", err)
				return
			}
			var ev Event
			if err := json.Unmarshal([]byte(msg.Payload), &ev); err != nil { continue }
			h.BroadcastLocal(ev)
		}
	}()
}
