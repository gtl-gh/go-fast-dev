package push

import (
	"context"
	"errors"
	"time"
)

// Config 定义 SSE Hub 配置。
type Config struct {
	MaxConnsPerUser int           `yaml:"max_conns_per_user" json:"max_conns_per_user"`
	MaxTotalConns   int           `yaml:"max_total_conns" json:"max_total_conns"`
	SendBufferSize  int           `yaml:"send_buffer_size" json:"send_buffer_size"`
	HeartbeatEvery  time.Duration `yaml:"heartbeat_every" json:"heartbeat_every"`
	WriteTimeout    time.Duration `yaml:"write_timeout" json:"write_timeout"`
	TicketTTL       time.Duration `yaml:"ticket_ttl" json:"ticket_ttl"`
	PubSubChannel   string        `yaml:"pubsub_channel" json:"pubsub_channel"`
}

// SetDefaults 填充安全默认值（仅当字段为 0 时回填；负数交由 Validate 显式拦截）。
func (c *Config) SetDefaults() {
	if c.MaxConnsPerUser == 0 {
		c.MaxConnsPerUser = 8
	}
	if c.MaxTotalConns == 0 {
		c.MaxTotalConns = 10000
	}
	if c.SendBufferSize == 0 {
		c.SendBufferSize = 64
	}
	if c.HeartbeatEvery == 0 {
		c.HeartbeatEvery = 25 * time.Second
	}
	if c.WriteTimeout == 0 {
		c.WriteTimeout = 5 * time.Second
	}
	if c.TicketTTL == 0 {
		c.TicketTTL = 30 * time.Second
	}
	if c.PubSubChannel == "" {
		c.PubSubChannel = "push:broadcast"
	}
}

// Validate 校验配置有效性。
func (c *Config) Validate() error {
	if c.MaxConnsPerUser < 1 || c.MaxTotalConns < 1 || c.SendBufferSize < 1 {
		return errors.New("push: connection and buffer limits must be positive")
	}
	return nil
}

// PushMessage 是统一的标准化推送消息体。
type PushMessage struct {
	MessageID string `json:"message_id"`
	Type      string `json:"type"`
	Source    string `json:"source,omitempty"`
	Message   string `json:"message,omitempty"`
	Data      any    `json:"data,omitempty"`
	Path      string `json:"path,omitempty"`
	Timestamp int64  `json:"timestamp"`
}

// Transport 抽象底层消息推送通道（默认实现 SSE，预留未来受控 WebSocket 扩展边界）。
type Transport interface {
	SendToUser(userID int64, msg PushMessage) int
	Broadcast(msg PushMessage) int
	Close(ctx context.Context) error
}

// Hooks 提供零强依赖可观测回调。
type Hooks struct {
	OnConnectChange func(totalConns int)
	OnSlowEvicted   func(userID int64, connID string)
}
