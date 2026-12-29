package treex

import (
	"errors"
	"testing"
)

type deptItem struct {
	ID       int64
	ParentID int64
	Name     string
}

func TestBuildMultiRootLeavesAndPathMap(t *testing.T) {
	items := []deptItem{
		{ID: 1, ParentID: 0, Name: "总部"},
		{ID: 2, ParentID: 1, Name: "研发"},
		{ID: 3, ParentID: 2, Name: "后端"},
		{ID: 4, ParentID: 99, Name: "断根分支"},
	}
	cfg := Config[deptItem, int64]{
		RootParentID: 0,
		GetID:        func(d deptItem) int64 { return d.ID },
		GetParentID:  func(d deptItem) int64 { return d.ParentID },
	}

	roots, err := BuildMultiRoot(items, cfg)
	if err != nil {
		t.Fatalf("BuildMultiRoot failed: %v", err)
	}
	if len(roots) != 2 {
		t.Fatalf("expected 2 roots (1 and orphan 4), got %d", len(roots))
	}
	leaves := LeafNodes(roots)
	if len(leaves) != 2 {
		t.Fatalf("expected 2 leaves, got %d", len(leaves))
	}
	paths := BuildPathMap(roots, "/", func(d deptItem) string { return d.Name })
	if paths["总部/研发/后端"] == nil || paths["总部/研发/后端"].ID != 3 {
		t.Fatalf("missing expected path map entry: %+v", paths)
	}
	if paths["断根分支"] == nil || paths["断根分支"].ID != 4 {
		t.Fatalf("missing orphan path map entry")
	}

	// 单根模式仅保留 ParentID == 0。
	single, err := Build(items, cfg)
	if err != nil || len(single) != 1 {
		t.Fatalf("expected 1 root in Build, got %d err=%v", len(single), err)
	}

	// 空输入返回非 nil 空切片。
	empty, err := BuildMultiRoot(nil, cfg)
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("expected non-nil empty slice")
	}
}

func TestCycleAndMaxDepthProtection(t *testing.T) {
	cfg := Config[deptItem, int64]{
		GetID:       func(d deptItem) int64 { return d.ID },
		GetParentID: func(d deptItem) int64 { return d.ParentID },
		MaxDepth:    2,
	}

	// A -> B -> A 环必须返回 ErrCycleDetected。
	cyclic := []deptItem{
		{ID: 1, ParentID: 2, Name: "A"},
		{ID: 2, ParentID: 1, Name: "B"},
	}
	if _, err := Build(cyclic, cfg); !errors.Is(err, ErrCycleDetected) {
		t.Fatalf("expected ErrCycleDetected, got %v", err)
	}
	// 自环必须返回 ErrCycleDetected。
	selfLoop := []deptItem{{ID: 1, ParentID: 1, Name: "Self"}}
	if _, err := BuildMultiRoot(selfLoop, cfg); !errors.Is(err, ErrCycleDetected) {
		t.Fatalf("expected ErrCycleDetected on self loop, got %v", err)
	}
	// 超深树必须返回 ErrMaxDepthExceeded。
	deep := []deptItem{
		{ID: 1, ParentID: 0, Name: "L1"},
		{ID: 2, ParentID: 1, Name: "L2"},
		{ID: 3, ParentID: 2, Name: "L3"},
	}
	if _, err := Build(deep, cfg); !errors.Is(err, ErrMaxDepthExceeded) {
		t.Fatalf("expected ErrMaxDepthExceeded, got %v", err)
	}
}
