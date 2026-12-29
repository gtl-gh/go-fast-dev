package captcha

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gtl-gh/go-fast-dev/errx"
	"github.com/gtl-gh/go-fast-dev/internal/testutil"
)

func TestOTPAtomicConcurrencyAndNoSingleErrorDoS(t *testing.T) {
	_, rdb := testutil.NewMiniRedis(t)
	svc, err := NewOTPService(rdb, OTPConfig{CodeLen: 6, TTL: 5 * time.Minute, MaxAttempts: 3})
	if err != nil {
		t.Fatalf("NewOTPService: %v", err)
	}
	ctx := context.Background()

	code, err := svc.Issue(ctx, "login", " Alice@Example.COM ")
	if err != nil || len(code) != 6 {
		t.Fatalf("Issue failed: %q err=%v", code, err)
	}
	if err := svc.Verify(ctx, "login", "alice@example.com", ""); err == nil {
		t.Fatalf("empty code must be rejected")
	}
	if err := svc.Verify(ctx, "evil_scene", "alice@example.com", code); err == nil {
		t.Fatalf("disallowed scene must be rejected")
	}
	if err := svc.Verify(ctx, "login", "alice@example.com", "000000"); err == nil && code != "000000" {
		t.Fatalf("wrong code should fail")
	}

	var wins atomic.Int32
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if err := svc.Verify(ctx, "login", "ALICE@example.com", code); err == nil {
				wins.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("expected exactly 1 concurrent OTP success, got %d", wins.Load())
	}

	code2, _ := svc.Issue(ctx, "reset_pwd", "bob@example.com")
	bad := "999999"
	if code2 == bad {
		bad = "888888"
	}
	for i := 0; i < 3; i++ {
		_ = svc.Verify(ctx, "reset_pwd", "bob@example.com", bad)
	}
	if err := svc.Verify(ctx, "reset_pwd", "bob@example.com", code2); err == nil {
		t.Fatalf("OTP should be exhausted and deleted after max attempts")
	}
}

func TestRiskAssessorBoundedSet(t *testing.T) {
	_, rdb := testutil.NewMiniRedis(t)
	ra, err := NewRiskAssessor(rdb, RiskConfig{}, Hooks{})
	if err != nil {
		t.Fatalf("NewRiskAssessor: %v", err)
	}
	ctx := context.Background()

	var lastLevel RiskLevel
	for i := 0; i < 50; i++ {
		lvl, err := ra.Assess(ctx, RiskInput{
			ClientIP: "203.0.113.7",
			Account:  fmt.Sprintf("user_%d@example.com", i),
		})
		if err != nil {
			t.Fatalf("Assess failed: %v", err)
		}
		lastLevel = lvl
	}
	card, err := rdb.SCard(ctx, "risk:ip_accts:203.0.113.7").Result()
	if err != nil || card > 16 {
		t.Fatalf("IP tracking set exceeded bound 16: got %d err=%v", card, err)
	}
	if lastLevel != RiskHigh {
		t.Fatalf("expected RiskHigh after spraying accounts, got %s", lastLevel)
	}
	lvl, _ := ra.Assess(ctx, RiskInput{SensitivePath: true})
	if lvl != RiskMedium {
		t.Fatalf("expected sensitive path baseline Medium, got %s", lvl)
	}
}

func TestPOWDynamicDifficultyNoRedisWriteOnBadAndReplayRejected(t *testing.T) {
	mr, rdb := testutil.NewMiniRedis(t)
	clk := testutil.NewFakeClock(time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC))
	pow, err := NewPOWService(rdb, POWConfig{
		HMACKey: "super-strong-pow-hmac-key-123456",
	}, clk.Now, Hooks{})
	if err != nil {
		t.Fatalf("NewPOWService: %v", err)
	}
	ctx := context.Background()

	chLow, secLow, err := pow.Issue(RiskLow)
	if err != nil {
		t.Fatalf("Issue low: %v", err)
	}
	chMed, _, err := pow.Issue(RiskMedium)
	if err != nil {
		t.Fatalf("Issue medium: %v", err)
	}
	if chMed.MaxNumber <= chLow.MaxNumber {
		t.Fatalf("medium difficulty must exceed low: %d <= %d", chMed.MaxNumber, chLow.MaxNumber)
	}

	err = pow.Verify(ctx, POWSolution{
		Algorithm: chLow.Algorithm,
		Challenge: chLow.Challenge,
		Salt:      chLow.Salt,
		Number:    secLow + 1,
		Signature: chLow.Signature,
	})
	if err == nil {
		t.Fatalf("wrong PoW solution should fail")
	}
	if len(mr.Keys()) != 0 {
		t.Fatalf("bad PoW solution wrote to redis: %v", mr.Keys())
	}

	sol := POWSolution{
		Algorithm: chLow.Algorithm,
		Challenge: chLow.Challenge,
		Salt:      chLow.Salt,
		Number:    secLow,
		Signature: chLow.Signature,
	}
	if err := pow.Verify(ctx, sol); err != nil {
		t.Fatalf("valid PoW rejected: %v", err)
	}
	err = pow.Verify(ctx, sol)
	var appErr *errx.AppError
	if !errors.As(err, &appErr) || appErr.Code != errx.CodePOWInvalid {
		t.Fatalf("replayed PoW should return CodePOWInvalid, got %v", err)
	}
}

func TestCaptchaConfigValidationAndRiskLevels(t *testing.T) {
	if (&OTPConfig{CodeLen: 2, TTL: time.Minute, MaxAttempts: 1}).Validate() == nil {
		t.Fatalf("invalid OTP code len should fail")
	}
	if (&OTPConfig{CodeLen: 6, TTL: 0, MaxAttempts: 1}).Validate() == nil {
		t.Fatalf("zero OTP ttl should fail")
	}
	if (&POWConfig{HMACKey: "short"}).Validate() == nil {
		t.Fatalf("short POW hmac key should fail")
	}
	if (&POWConfig{HMACKey: "0123456789abcdef", TTL: 0, LowMaxNumber: 10, MediumMaxNumber: 20}).Validate() == nil {
		t.Fatalf("zero POW ttl should fail")
	}
	if (&RiskConfig{Window: 0, MaxTrackedPerIP: 1}).Validate() == nil {
		t.Fatalf("zero Risk window should fail")
	}
	if RiskLow.String() != "LOW" || RiskMedium.String() != "MEDIUM" || RiskHigh.String() != "HIGH" || RiskLevel(99).String() != "UNKNOWN" {
		t.Fatalf("unexpected RiskLevel string representations")
	}

	_, rdb := testutil.NewMiniRedis(t)
	if _, err := NewOTPService(nil, OTPConfig{}); err == nil {
		t.Fatalf("nil redis client must fail")
	}
	if _, err := NewRiskAssessor(nil, RiskConfig{}, Hooks{}); err == nil {
		t.Fatalf("nil redis client must fail")
	}
	if _, err := NewPOWService(nil, POWConfig{HMACKey: "0123456789abcdef"}, nil, Hooks{}); err == nil {
		t.Fatalf("nil redis client must fail")
	}

	clk := testutil.NewFakeClock(time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC))
	var powPassed, powFailed int
	pow, _ := NewPOWService(rdb, POWConfig{HMACKey: "0123456789abcdef", TTL: time.Minute}, clk.Now, Hooks{
		OnPOWResult: func(ok bool) {
			if ok {
				powPassed++
			} else {
				powFailed++
			}
		},
	})
	ch, sec, _ := pow.Issue(RiskHigh)
	clk.Advance(2 * time.Minute)
	if err := pow.Verify(t.Context(), POWSolution{
		Algorithm: ch.Algorithm, Challenge: ch.Challenge, Salt: ch.Salt, Number: sec, Signature: ch.Signature,
	}); err == nil || powFailed != 1 {
		t.Fatalf("expired PoW must fail and trigger hook")
	}
	if err := pow.Verify(t.Context(), POWSolution{}); err == nil {
		t.Fatalf("empty PoW must fail")
	}
	ch2, sec2, _ := pow.Issue(RiskLow)
	if err := pow.Verify(t.Context(), POWSolution{
		Algorithm: ch2.Algorithm, Challenge: ch2.Challenge, Salt: ch2.Salt, Number: sec2, Signature: "bad",
	}); err == nil {
		t.Fatalf("bad signature PoW must fail")
	}
	if powPassed != 0 {
		t.Fatalf("powPassed should remain 0")
	}

	var elevated int
	ra, _ := NewRiskAssessor(rdb, RiskConfig{}, Hooks{OnRiskElevated: func(RiskLevel, string) { elevated++ }})
	if lvl, _ := ra.Assess(t.Context(), RiskInput{AccountFails: 2}); lvl != RiskMedium {
		t.Fatalf("expected Medium on 2 fails, got %s", lvl)
	}
	if lvl, _ := ra.Assess(t.Context(), RiskInput{AccountFails: 5}); lvl != RiskHigh {
		t.Fatalf("expected High on 5 fails, got %s", lvl)
	}
	if elevated != 2 {
		t.Fatalf("expected 2 elevated hooks, got %d", elevated)
	}
}
