package push

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/goleak"

	"github.com/gtl-gh/go-fast-dev/internal/testutil"
)

func TestHubMultiTabSlowConsumerLimitsTicketAndPubSub(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent())

	mr, rdb := testutil.NewMiniRedis(t)
	ctx := context.Background()

	// 一次性 Ticket 防重放。
	ts := NewTicketStore(rdb, "sse:ticket", 30*time.Second)
	ticket, err := ts.Issue(ctx, 7)
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	uid, err := ts.Consume(ctx, ticket)
	if err != nil || uid != 7 {
		t.Fatalf("Consume: uid=%d err=%v", uid, err)
	}
	if _, err := ts.Consume(ctx, ticket); err == nil {
		t.Fatalf("ticket must be single-use")
	}

	connected := make(chan int, 8)
	var evicted int
	hub, err := NewHub(Config{MaxConnsPerUser: 3, MaxTotalConns: 5, SendBufferSize: 2, HeartbeatEvery: 10 * time.Second}, nil, Hooks{
		OnSlowEvicted:   func(int64, string) { evicted++ },
		OnConnectChange: func(total int) { connected <- total },
	})
	if err != nil {
		t.Fatalf("NewHub: %v", err)
	}

	// 同用户 3 Tab 共存，第 4 个拒绝。
	c1, err := hub.Register(7)
	if err != nil {
		t.Fatalf("c1: %v", err)
	}
	c2, err := hub.Register(7)
	if err != nil {
		t.Fatalf("c2: %v", err)
	}
	c3, err := hub.Register(7)
	if err != nil {
		t.Fatalf("c3: %v", err)
	}
	if _, err := hub.Register(7); err == nil {
		t.Fatalf("expected MaxConnsPerUser limit enforced")
	}
	if hub.TotalConns() != 3 {
		t.Fatalf("expected 3 conns, got %d", hub.TotalConns())
	}

	// 塞满缓冲触发慢消费者驱逐，不阻塞发送方。
	hub.SendToUser(7, PushMessage{Type: "notice", Message: "1"})
	hub.SendToUser(7, PushMessage{Type: "notice", Message: "2"})
	hub.SendToUser(7, PushMessage{Type: "notice", Message: "3"})
	if evicted != 3 || hub.TotalConns() != 0 {
		t.Fatalf("expected 3 slow clients evicted, evicted=%d remain=%d", evicted, hub.TotalConns())
	}
	_ = c1
	_ = c2
	_ = c3

	// Redis Pub/Sub 跨实例投递。
	if err := hub.AttachPubSub(ctx, rdb); err != nil {
		t.Fatalf("AttachPubSub: %v", err)
	}
	sub, _ := hub.Register(9)
	if err := hub.PublishCluster(ctx, rdb, 9, PushMessage{Type: "alert", Message: "hi"}); err != nil {
		t.Fatalf("PublishCluster: %v", err)
	}
	select {
	case frame := <-sub.sendCh:
		if !strings.Contains(string(frame), `"hi"`) {
			t.Fatalf("unexpected frame: %s", string(frame))
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for pubsub SSE frame")
	}

	// ServeSSE 响应头检查。
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/sse", func(c *gin.Context) {
		hub.ServeSSE(c, 11)
	})
	srv := httptest.NewServer(r)
	reqCtx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		req, _ := http.NewRequestWithContext(reqCtx, http.MethodGet, srv.URL+"/sse", nil)
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			if resp.Header.Get("X-Accel-Buffering") != "no" {
				t.Errorf("missing X-Accel-Buffering: no")
			}
			_ = resp.Body.Close()
		}
	}()
	// 通过 OnConnectChange channel 等待 SSE 连接登记完成（杜绝 time.Sleep）。
	waitConnected := time.NewTimer(2 * time.Second)
	defer waitConnected.Stop()
	for {
		select {
		case total := <-connected:
			if total >= 2 {
				goto sseReady
			}
		case <-waitConnected.C:
			t.Fatalf("timed out waiting for SSE connection registration")
		}
	}
sseReady:
	cancel()
	wg.Wait()
	srv.Close()

	if err := hub.Close(ctx); err != nil {
		t.Fatalf("hub Close: %v", err)
	}
	if err := rdb.Close(); err != nil {
		t.Fatalf("rdb Close: %v", err)
	}
	mr.Close()
}

func TestPushConfigLimitsAndTicketBoundaries(t *testing.T) {
	if (&Config{MaxConnsPerUser: 0, MaxTotalConns: 1, SendBufferSize: 1}).Validate() == nil {
		t.Fatalf("invalid push config must fail")
	}
	if _, err := NewHub(Config{MaxConnsPerUser: -1}, nil, Hooks{}); err == nil {
		t.Fatalf("expected error on invalid config")
	}
	hub, _ := NewHub(Config{MaxConnsPerUser: 2, MaxTotalConns: 2, SendBufferSize: 2}, nil, Hooks{})
	if _, err := hub.Register(0); err == nil {
		t.Fatalf("invalid userID must fail")
	}
	c1, _ := hub.Register(1)
	c2, _ := hub.Register(2)
	if _, err := hub.Register(3); err == nil {
		t.Fatalf("expected MaxTotalConns limit enforced")
	}
	if sent := hub.Broadcast(PushMessage{Type: "sys", Message: "all"}); sent != 2 {
		t.Fatalf("expected broadcast sent=2, got %d", sent)
	}
	hub.Unregister(nil)
	hub.Unregister(c1)
	hub.Unregister(c2)

	if err := hub.Close(context.Background()); err != nil {
		t.Fatalf("hub Close: %v", err)
	}
	if _, err := hub.Register(1); err == nil {
		t.Fatalf("register after close must fail")
	}

	_, rdb := testutil.NewMiniRedis(t)
	ts := NewTicketStore(rdb, "", 0)
	if _, err := ts.Issue(context.Background(), 0); err == nil {
		t.Fatalf("invalid userID ticket issue must fail")
	}
	if _, err := ts.Consume(context.Background(), ""); err == nil {
		t.Fatalf("empty ticket consume must fail")
	}

	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/sse", nil)
	hub.ServeSSE(c, 1)
}

func TestServeSSEDeliveryHeartbeatAndClusterBroadcast(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent())

	mr, rdb := testutil.NewMiniRedis(t)
	ctx := context.Background()
	connected := make(chan int, 8)
	hub, err := NewHub(Config{
		MaxConnsPerUser: 4,
		MaxTotalConns:   10,
		SendBufferSize:  8,
		HeartbeatEvery:  40 * time.Millisecond,
		WriteTimeout:    time.Second,
		PubSubChannel:   "push:test:bcast",
	}, nil, Hooks{
		OnConnectChange: func(total int) { connected <- total },
	})
	if err != nil {
		t.Fatalf("NewHub: %v", err)
	}
	if err := hub.AttachPubSub(ctx, rdb); err != nil {
		t.Fatalf("AttachPubSub: %v", err)
	}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/sse", func(c *gin.Context) {
		hub.ServeSSE(c, 42)
	})
	srv := httptest.NewServer(r)
	defer srv.Close()

	reqCtx, cancel := context.WithCancel(ctx)
	gotMsg := make(chan string, 1)
	gotPing := make(chan struct{}, 1)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		req, _ := http.NewRequestWithContext(reqCtx, http.MethodGet, srv.URL+"/sse", nil)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return
		}
		defer func() { _ = resp.Body.Close() }()
		buf := make([]byte, 1024)
		acc := ""
		for {
			n, rErr := resp.Body.Read(buf)
			if n > 0 {
				acc += string(buf[:n])
				if strings.Contains(acc, `"cluster-hello"`) {
					select {
					case gotMsg <- acc:
					default:
					}
				}
				if strings.Contains(acc, ": ping") {
					select {
					case gotPing <- struct{}{}:
					default:
					}
				}
			}
			if rErr != nil {
				return
			}
		}
	}()

	// 等待 SSE 连接登记完成。
	select {
	case total := <-connected:
		if total < 1 {
			t.Fatalf("expected >=1 connected, got %d", total)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for SSE connect")
	}

	// 全服广播（TargetUserID == 0）。
	if err := hub.PublishCluster(ctx, rdb, 0, PushMessage{Message: "cluster-hello"}); err != nil {
		t.Fatalf("PublishCluster broadcast: %v", err)
	}
	select {
	case <-gotMsg:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for SSE broadcast message")
	}
	select {
	case <-gotPing:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for SSE heartbeat")
	}

	cancel()
	wg.Wait()
	if err := hub.Close(ctx); err != nil {
		t.Fatalf("hub Close: %v", err)
	}
	if err := rdb.Close(); err != nil {
		t.Fatalf("rdb Close: %v", err)
	}
	mr.Close()
}
