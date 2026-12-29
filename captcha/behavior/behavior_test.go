package behavior

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/gtl-gh/go-fast-dev/captcha"
	"github.com/gtl-gh/go-fast-dev/internal/testutil"
)

func humanLikeTrack() []TrackPoint {
	return []TrackPoint{
		{X: 0, Y: 0, T: 0},
		{X: 8, Y: 1, T: 50},
		{X: 25, Y: 1, T: 95},
		{X: 52, Y: 2, T: 140},
		{X: 70, Y: 2, T: 210},
		{X: 76, Y: 2, T: 320},
	}
}

func uniformBotTrack() []TrackPoint {
	return []TrackPoint{
		{X: 0, Y: 0, T: 0},
		{X: 10, Y: 0, T: 50},
		{X: 20, Y: 0, T: 100},
		{X: 30, Y: 0, T: 150},
		{X: 40, Y: 0, T: 200},
		{X: 50, Y: 0, T: 250},
	}
}

func TestSlideBehaviorSecurityRulesAndConcurrency(t *testing.T) {
	_, rdb := testutil.NewMiniRedis(t)
	clk := testutil.NewFakeClock(time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC))

	svc, err := NewSlideService(rdb, Config{}, clk.Now)
	if err != nil {
		t.Fatalf("NewSlideService: %v", err)
	}
	// 编译期确认实现 captcha.HumanVerifier SPI。
	var _ captcha.HumanVerifier = svc

	ctx := context.Background()
	ch, err := svc.Generate(ctx)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if ch.ChallengeID == "" || !strings.HasPrefix(ch.MasterImage, "data:image/") || !strings.HasPrefix(ch.TileImage, "data:image/") {
		t.Fatalf("invalid generated challenge assets")
	}

	rawX, _ := rdb.HGet(ctx, "bcap:"+ch.ChallengeID, "x").Result()
	targetX, _ := strconv.ParseInt(rawX, 10, 64)

	// 空 challengeID 必拒。
	if err := svc.VerifyPayload(ctx, VerifyPayload{ChallengeID: "", X: targetX, Track: humanLikeTrack()}); err == nil {
		t.Fatalf("empty challengeID must be rejected")
	}
	// 零方差匀速直线轨迹必拒。
	if err := svc.VerifyPayload(ctx, VerifyPayload{ChallengeID: ch.ChallengeID, X: targetX, Track: uniformBotTrack()}); err == nil {
		t.Fatalf("uniform bot track must be rejected")
	}
	// 低于服务端耗时下限 (<250ms) 瞬移必拒。
	clk.Advance(100 * time.Millisecond)
	if err := svc.VerifyPayload(ctx, VerifyPayload{ChallengeID: ch.ChallengeID, X: targetX, Track: humanLikeTrack()}); err == nil {
		t.Fatalf("fast <250ms teleport must be rejected")
	}

	// 推进超过 250ms，并发 10 路正确解仅 1 次成功。
	clk.Advance(500 * time.Millisecond)
	payload, _ := json.Marshal(VerifyPayload{ChallengeID: ch.ChallengeID, X: targetX, Track: humanLikeTrack()})
	var wins atomic.Int32
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if err := svc.Verify(ctx, string(payload), "127.0.0.1"); err == nil {
				wins.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("expected exactly 1 concurrent slide success, got %d", wins.Load())
	}

	// 错 3 次作废。
	ch2, _ := svc.Generate(ctx)
	rawX2, _ := rdb.HGet(ctx, "bcap:"+ch2.ChallengeID, "x").Result()
	targetX2, _ := strconv.ParseInt(rawX2, 10, 64)
	clk.Advance(time.Second)
	for i := 0; i < 3; i++ {
		_ = svc.VerifyPayload(ctx, VerifyPayload{ChallengeID: ch2.ChallengeID, X: targetX2 + 100, Track: humanLikeTrack()})
	}
	if err := svc.VerifyPayload(ctx, VerifyPayload{ChallengeID: ch2.ChallengeID, X: targetX2, Track: humanLikeTrack()}); err == nil {
		t.Fatalf("challenge should be revoked after 3 failures")
	}
}

func TestLoadBackgroundsFromFSAndCustomInject(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 300, 200))
	for y := 0; y < 200; y++ {
		for x := 0; x < 300; x++ {
			img.SetNRGBA(x, y, color.NRGBA{uint8(x % 255), uint8(y % 255), 180, 255})
		}
	}
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	memFS := fstest.MapFS{
		"bg/custom.png": &fstest.MapFile{Data: pngBuf.Bytes()},
		"bg/ignore.txt": &fstest.MapFile{Data: []byte("skip")},
	}

	bgs, err := LoadBackgroundsFromFS(memFS, "bg")
	if err != nil || len(bgs) != 1 {
		t.Fatalf("LoadBackgroundsFromFS failed: len=%d err=%v", len(bgs), err)
	}
	if _, err := LoadBackgroundsFromFS(nil, "bg"); err == nil {
		t.Fatalf("nil fs must fail")
	}
	if _, err := LoadBackgroundsFromFS(fstest.MapFS{"empty/a.txt": &fstest.MapFile{Data: []byte("x")}}, "empty"); err == nil {
		t.Fatalf("empty image dir must fail")
	}

	_, rdb := testutil.NewMiniRedis(t)
	svc, err := NewSlideService(rdb, Config{Backgrounds: bgs}, nil)
	if err != nil {
		t.Fatalf("NewSlideService with custom backgrounds failed: %v", err)
	}
	ch, err := svc.Generate(context.Background())
	if err != nil || ch.MasterImage == "" {
		t.Fatalf("Generate with custom background failed: %v", err)
	}
}
