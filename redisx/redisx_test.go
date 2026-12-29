package redisx

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"go.uber.org/goleak"

	"github.com/gtl-gh/go-fast-dev/internal/testutil"
)

func TestScanAndUnlink(t *testing.T) {
	_, rdb := testutil.NewMiniRedis(t)
	ctx := context.Background()
	for i := 0; i < 25; i++ {
		if err := rdb.Set(ctx, fmt.Sprintf("pref:%d", i), "1", time.Minute).Err(); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	if err := rdb.Set(ctx, "other:1", "1", time.Minute).Err(); err != nil {
		t.Fatalf("seed other: %v", err)
	}

	deleted, err := ScanAndUnlink(ctx, rdb, "pref:*", 7, 10)
	if err != nil {
		t.Fatalf("ScanAndUnlink limited: %v", err)
	}
	if deleted != 10 {
		t.Fatalf("expected 10 deleted due to maxKeys, got %d", deleted)
	}
	rest, err := ScanAndUnlink(ctx, rdb, "pref:*", 5, 0)
	if err != nil || rest != 15 {
		t.Fatalf("expected 15 remaining deleted, got %d err=%v", rest, err)
	}
	if n, _ := rdb.Exists(ctx, "other:1").Result(); n != 1 {
		t.Fatalf("unrelated key was deleted!")
	}
	if _, err := ScanAndUnlink(ctx, nil, "a:*", 10, 0); err == nil {
		t.Fatalf("expected nil client error")
	}
}

func TestNextSequenceConcurrentAndSelfHeal(t *testing.T) {
	mr, rdb := testutil.NewMiniRedis(t)
	ctx := context.Background()

	// 参数校验。
	if _, err := NextSequence(ctx, rdb, "seq:test", 0, 60); err == nil {
		t.Fatalf("expected step<=0 error")
	}
	if _, err := NextSequence(ctx, rdb, "seq:test", 1, 0); err == nil {
		t.Fatalf("expected ttl<=0 error")
	}

	// 并发 20 路递增，确保严格无重复且 TTL 存在。
	const workers = 20
	vals := make(chan int64, workers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			v, err := NextSequence(ctx, rdb, "seq:order:20261229", 1, 300)
			if err != nil {
				t.Errorf("NextSequence failed: %v", err)
				return
			}
			vals <- v
		}()
	}
	close(start)
	wg.Wait()
	close(vals)
	seen := make(map[int64]struct{}, workers)
	for v := range vals {
		seen[v] = struct{}{}
	}
	if len(seen) != workers {
		t.Fatalf("expected %d unique sequences, got %d", workers, len(seen))
	}

	// 活跃键 TTL 不得被后续调用续期。
	mr.FastForward(100 * time.Second)
	if _, err := NextSequence(ctx, rdb, "seq:order:20261229", 1, 300); err != nil {
		t.Fatalf("NextSequence: %v", err)
	}
	ttl := mr.TTL("seq:order:20261229")
	if ttl > 220*time.Second || ttl <= 0 {
		t.Fatalf("expected TTL around 200s (not refreshed), got %v", ttl)
	}

	// 遗留无 TTL 键应被自动自愈设置过期时间。
	if err := rdb.Set(ctx, "seq:legacy", 5, 0).Err(); err != nil {
		t.Fatalf("set legacy: %v", err)
	}
	v, err := NextSequence(ctx, rdb, "seq:legacy", 2, 120)
	if err != nil || v != 7 {
		t.Fatalf("expected 7, got %d err=%v", v, err)
	}
	if mr.TTL("seq:legacy") <= 0 {
		t.Fatalf("legacy key without TTL was not healed")
	}
}

func TestCacheSpecPrefixAndPubSub(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent())

	if err := (CacheSpec{Prefix: "user", TTL: 0}).Validate(); err == nil {
		t.Fatalf("expected zero TTL rejected")
	}
	spec := CacheSpec{Prefix: "user", TTL: time.Minute}
	if err := spec.Validate(); err != nil || spec.Key("42") != "user:42" {
		t.Fatalf("unexpected spec behavior: err=%v key=%s", err, spec.Key("42"))
	}
	if got := NewKeyPrefix("app:").Apply("k1"); got != "app:k1" {
		t.Fatalf("unexpected prefixed key: %s", got)
	}
	if got := NewKeyPrefix("").Apply("k1"); got != "k1" {
		t.Fatalf("unexpected empty prefix key: %s", got)
	}

	mr, rdb := testutil.NewMiniRedis(t)
	ctx := context.Background()
	if err := rdb.Set(ctx, "keep", "old", 5*time.Minute).Err(); err != nil {
		t.Fatalf("set keep: %v", err)
	}
	if err := SetKeepTTL(ctx, rdb, "keep", "new"); err != nil {
		t.Fatalf("SetKeepTTL: %v", err)
	}
	if val, _ := rdb.Get(ctx, "keep").Result(); val != "new" {
		t.Fatalf("expected new, got %q", val)
	}

	received := make(chan string, 1)
	unsub, err := Subscribe(ctx, rdb, []string{"chan:a"}, func(channel, payload string) {
		received <- channel + ":" + payload
	})
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	if err := rdb.Publish(ctx, "chan:a", "hello").Err(); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	select {
	case msg := <-received:
		if msg != "chan:a:hello" {
			t.Fatalf("unexpected pubsub message: %q", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for pubsub message")
	}
	if err := unsub(); err != nil {
		t.Fatalf("unsubscribe: %v", err)
	}
	if err := rdb.Close(); err != nil {
		t.Fatalf("close rdb: %v", err)
	}
	mr.Close()
}

func TestRedisxValidationBoundaries(t *testing.T) {
	if err := (CacheSpec{Prefix: "", TTL: 1}).Validate(); err == nil {
		t.Fatalf("empty prefix must fail")
	}
	if _, err := ScanAndUnlink(context.Background(), nil, "a:*", 10, 0); err == nil {
		t.Fatalf("nil client must fail")
	}
	_, rdb := testutil.NewMiniRedis(t)
	if _, err := ScanAndUnlink(context.Background(), rdb, "", 10, 0); err == nil {
		t.Fatalf("empty pattern must fail")
	}
	if err := SetKeepTTL(context.Background(), nil, "k", "v"); err == nil {
		t.Fatalf("nil client SetKeepTTL must fail")
	}
	if _, err := NextSequence(context.Background(), nil, "s", 1, 10); err == nil {
		t.Fatalf("nil client NextSequence must fail")
	}
	if _, err := NextSequence(context.Background(), rdb, "", 1, 10); err == nil {
		t.Fatalf("empty key NextSequence must fail")
	}
	if _, err := Subscribe(context.Background(), nil, []string{"a"}, func(string, string) {}); err == nil {
		t.Fatalf("nil client Subscribe must fail")
	}
	if _, err := Subscribe(context.Background(), rdb, nil, func(string, string) {}); err == nil {
		t.Fatalf("empty channels Subscribe must fail")
	}
	if _, err := Subscribe(context.Background(), rdb, []string{"a"}, nil); err == nil {
		t.Fatalf("nil handler Subscribe must fail")
	}
}
