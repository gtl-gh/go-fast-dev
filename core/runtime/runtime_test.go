package runtime

import (
	"context"
	"testing"
	"time"
)

func TestRuntimePhasesAndShutdownReverseOrder(t *testing.T) {
	rt := NewConfig()

	var afterCount int
	rt.SetPhase(AfterResource, func() { afterCount++ })
	rt.RunPhase(AfterResource)
	rt.RunPhase(AfterResource)
	if afterCount != 2 {
		t.Fatalf("AfterResource should be reentrant, ran %d times", afterCount)
	}

	var listenCount int
	rt.SetPhase(AfterListen, func() { listenCount++ })
	rt.RunPhase(AfterListen)
	rt.RunPhase(AfterListen)
	if listenCount != 1 || !rt.PhaseSealed(AfterListen) {
		t.Fatalf("AfterListen should run once and seal, ran=%d sealed=%v", listenCount, rt.PhaseSealed(AfterListen))
	}

	var order []int
	rt.SetShutdown(func(context.Context) { order = append(order, 1) })
	rt.SetShutdown(func(context.Context) { order = append(order, 2) })
	if err := rt.RunShutdown(context.Background()); err != nil {
		t.Fatalf("RunShutdown error: %v", err)
	}
	if len(order) != 2 || order[0] != 2 || order[1] != 1 {
		t.Fatalf("expected reverse shutdown [2 1], got %v", order)
	}

	// 验证超时返回 ctx.Err()。
	rt2 := NewConfig()
	release := make(chan struct{})
	rt2.SetShutdown(func(context.Context) { <-release })
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if err := rt2.RunShutdown(ctx); err == nil {
		t.Fatal("expected deadline error from blocked shutdown callback")
	}
	close(release)
}
