package push

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/gtl-gh/go-fast-dev/dbx"
	"github.com/gtl-gh/go-fast-dev/errx"
)

// ServeSSE 处理单次 SSE 握手与独立 writeLoop 写出（强制 X-Accel-Buffering: no 与心跳串行写）。
func (h *Hub) ServeSSE(c *gin.Context, userID int64) {
	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		errx.RespondError(c, errx.ErrInternal.WithMessage("当前环境不支持 SSE"), h.logger)
		return
	}
	client, err := h.Register(userID)
	if err != nil {
		errx.RespondError(c, err, h.logger)
		return
	}
	defer h.Unregister(client)

	hdr := c.Writer.Header()
	hdr.Set("Content-Type", "text/event-stream; charset=utf-8")
	hdr.Set("Cache-Control", "no-cache, no-transform")
	hdr.Set("Connection", "keep-alive")
	hdr.Set("X-Accel-Buffering", "no")
	c.Status(http.StatusOK)
	flusher.Flush()

	rc := http.NewResponseController(c.Writer)
	ticker := time.NewTicker(h.cfg.HeartbeatEvery)
	defer ticker.Stop()

	reqCtx := c.Request.Context()
	for {
		select {
		case <-reqCtx.Done():
			// 客户端主动断开属于正常行为，降噪为 Debug 级避免错误告警风暴。
			h.logger.Debug("sse client disconnected", "user_id", userID, "conn_id", client.ID)
			return
		case <-client.done:
			return
		case frame := <-client.sendCh:
			_ = rc.SetWriteDeadline(time.Now().Add(h.cfg.WriteTimeout))
			if _, err := c.Writer.Write(frame); err != nil {
				h.logger.Debug("sse write closed", "user_id", userID, "conn_id", client.ID, "err", err)
				return
			}
			flusher.Flush()
		case <-ticker.C:
			_ = rc.SetWriteDeadline(time.Now().Add(h.cfg.WriteTimeout))
			if _, err := c.Writer.Write([]byte(": ping\n\n")); err != nil {
				h.logger.Debug("sse heartbeat closed", "user_id", userID, "conn_id", client.ID, "err", err)
				return
			}
			flusher.Flush()
		}
	}
}

func formatSSEFrame(msg PushMessage) ([]byte, error) {
	if msg.MessageID == "" {
		msg.MessageID = dbx.NewUUIDv7()
	}
	if msg.Timestamp == 0 {
		msg.Timestamp = time.Now().UnixMilli()
	}
	raw, err := json.Marshal(msg)
	if err != nil {
		return nil, err
	}
	evType := msg.Type
	if evType == "" {
		evType = "message"
	}
	return []byte(fmt.Sprintf("id: %s\nevent: %s\ndata: %s\n\n", msg.MessageID, evType, raw)), nil
}
