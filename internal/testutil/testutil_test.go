package testutil

import (
	"context"
	"testing"
	"time"
)

func TestNewMiniRedis(t *testing.T) {
	mr, rdb := NewMiniRedis(t)
	ctx := context.Background()
	if err := rdb.Set(ctx, "k", "v", time.Minute).Err(); err != nil {
		t.Fatalf("set failed: %v", err)
	}
	got, err := rdb.Get(ctx, "k").Result()
	if err != nil || got != "v" {
		t.Fatalf("unexpected get: %q, err=%v", got, err)
	}
	mr.FastForward(2 * time.Minute)
	if mr.Exists("k") {
		t.Fatalf("expected key to expire after FastForward")
	}
}

func TestNewSQLiteDB(t *testing.T) {
	type item struct {
		ID   int64  `gorm:"primaryKey"`
		Name string `gorm:"size:64"`
	}
	db := NewSQLiteDB(t)
	if err := db.AutoMigrate(&item{}); err != nil {
		t.Fatalf("automigrate failed: %v", err)
	}
	if err := db.Create(&item{ID: 1, Name: "ok"}).Error; err != nil {
		t.Fatalf("create failed: %v", err)
	}
	var got item
	if err := db.First(&got, 1).Error; err != nil || got.Name != "ok" {
		t.Fatalf("unexpected row: %+v, err=%v", got, err)
	}
}

func TestFakeClock(t *testing.T) {
	base := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	clk := NewFakeClock(base)
	if !clk.Now().Equal(base) {
		t.Fatalf("expected %v, got %v", base, clk.Now())
	}
	clk.Advance(10 * time.Second)
	if !clk.Now().Equal(base.Add(10 * time.Second)) {
		t.Fatalf("advance failed: %v", clk.Now())
	}
	clk.Advance(-5 * time.Second)
	if !clk.Now().Equal(base.Add(5 * time.Second)) {
		t.Fatalf("rollback failed: %v", clk.Now())
	}
	target := base.Add(time.Hour)
	clk.Set(target)
	if !clk.Now().Equal(target) {
		t.Fatalf("set failed: %v", clk.Now())
	}
}
