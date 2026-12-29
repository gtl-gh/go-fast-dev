package treex

import (
	"errors"
	"strings"
)

// DefaultMaxDepth 是树遍历的默认最大深度上限，防止恶意深层数据耗尽栈空间。
const DefaultMaxDepth = 64

var (
	// ErrCycleDetected 表示输入节点关系存在环路。
	ErrCycleDetected = errors.New("treex: cycle detected")
	// ErrMaxDepthExceeded 表示树深度超过配置上限。
	ErrMaxDepthExceeded = errors.New("treex: max depth exceeded")
)

// Node 是泛型树节点容器。
type Node[T any, ID comparable] struct {
	ID       ID             `json:"id"`
	ParentID ID             `json:"parent_id"`
	Data     T              `json:"data"`
	Children []*Node[T, ID] `json:"children"`
}

// Config 定义树构建选项与访问器。
type Config[T any, ID comparable] struct {
	RootParentID ID
	MaxDepth     int
	GetID        func(T) ID
	GetParentID  func(T) ID
}

// Build 按指定 RootParentID 构建单根或多根树，内置环检测与最大深度保护。
func Build[T any, ID comparable](items []T, cfg Config[T, ID]) ([]*Node[T, ID], error) {
	if len(items) == 0 {
		return []*Node[T, ID]{}, nil
	}
	maxDepth := cfg.MaxDepth
	if maxDepth <= 0 {
		maxDepth = DefaultMaxDepth
	}
	nodes := make(map[ID]*Node[T, ID], len(items))
	order := make([]ID, 0, len(items))
	for _, item := range items {
		id := cfg.GetID(item)
		if _, dup := nodes[id]; !dup {
			order = append(order, id)
		}
		nodes[id] = &Node[T, ID]{
			ID:       id,
			ParentID: cfg.GetParentID(item),
			Data:     item,
			Children: []*Node[T, ID]{},
		}
	}

	roots := make([]*Node[T, ID], 0)
	for _, id := range order {
		n := nodes[id]
		if n.ParentID == cfg.RootParentID {
			roots = append(roots, n)
			continue
		}
		if parent, ok := nodes[n.ParentID]; ok {
			parent.Children = append(parent.Children, n)
		}
	}

	if err := detectCyclesAndDepth(nodes, roots, maxDepth); err != nil {
		return nil, err
	}
	return roots, nil
}

// BuildMultiRoot 通过 allParentIDs - allNodeIDs 自动识别所有断根子树，适配 datascope 裁剪后的树列表。
func BuildMultiRoot[T any, ID comparable](items []T, cfg Config[T, ID]) ([]*Node[T, ID], error) {
	if len(items) == 0 {
		return []*Node[T, ID]{}, nil
	}
	maxDepth := cfg.MaxDepth
	if maxDepth <= 0 {
		maxDepth = DefaultMaxDepth
	}
	nodes := make(map[ID]*Node[T, ID], len(items))
	order := make([]ID, 0, len(items))
	for _, item := range items {
		id := cfg.GetID(item)
		if _, dup := nodes[id]; !dup {
			order = append(order, id)
		}
		nodes[id] = &Node[T, ID]{
			ID:       id,
			ParentID: cfg.GetParentID(item),
			Data:     item,
			Children: []*Node[T, ID]{},
		}
	}

	roots := make([]*Node[T, ID], 0)
	for _, id := range order {
		n := nodes[id]
		if parent, ok := nodes[n.ParentID]; ok && n.ParentID != n.ID {
			parent.Children = append(parent.Children, n)
		} else {
			roots = append(roots, n)
		}
	}

	if err := detectCyclesAndDepth(nodes, roots, maxDepth); err != nil {
		return nil, err
	}
	return roots, nil
}

// LeafNodes 提取全部叶子节点（空输入返回非 nil 空切片）。
func LeafNodes[T any, ID comparable](roots []*Node[T, ID]) []*Node[T, ID] {
	out := make([]*Node[T, ID], 0)
	var walk func(list []*Node[T, ID], seen map[ID]bool)
	walk = func(list []*Node[T, ID], seen map[ID]bool) {
		for _, n := range list {
			if n == nil || seen[n.ID] {
				continue
			}
			seen[n.ID] = true
			if len(n.Children) == 0 {
				out = append(out, n)
				continue
			}
			walk(n.Children, seen)
		}
	}
	walk(roots, make(map[ID]bool))
	return out
}

// BuildPathMap 构建 "根/子/叶" -> *Node 的路径映射，支撑 excel 树形字典双向转换。
func BuildPathMap[T any, ID comparable](roots []*Node[T, ID], sep string, label func(T) string) map[string]*Node[T, ID] {
	if sep == "" {
		sep = "/"
	}
	out := make(map[string]*Node[T, ID])
	var walk func(list []*Node[T, ID], prefix string, seen map[ID]bool)
	walk = func(list []*Node[T, ID], prefix string, seen map[ID]bool) {
		for _, n := range list {
			if n == nil || seen[n.ID] {
				continue
			}
			seen[n.ID] = true
			seg := strings.TrimSpace(label(n.Data))
			full := seg
			if prefix != "" {
				full = prefix + sep + seg
			}
			out[full] = n
			if len(n.Children) > 0 {
				walk(n.Children, full, seen)
			}
		}
	}
	walk(roots, "", make(map[ID]bool))
	return out
}

func detectCyclesAndDepth[T any, ID comparable](nodes map[ID]*Node[T, ID], roots []*Node[T, ID], maxDepth int) error {
	// 状态：0 未访问，1 访问栈中，2 已完成。
	state := make(map[ID]uint8, len(nodes))
	var dfs func(n *Node[T, ID], depth int) error
	dfs = func(n *Node[T, ID], depth int) error {
		// 必须先判环再判深度，避免 A->B->A 在小 MaxDepth 下被误报为超深。
		if state[n.ID] == 1 {
			return ErrCycleDetected
		}
		if state[n.ID] == 2 {
			return nil
		}
		if depth > maxDepth {
			return ErrMaxDepthExceeded
		}
		state[n.ID] = 1
		for _, ch := range n.Children {
			if err := dfs(ch, depth+1); err != nil {
				return err
			}
		}
		state[n.ID] = 2
		return nil
	}

	for _, r := range roots {
		if err := dfs(r, 1); err != nil {
			return err
		}
	}
	// 纯环（如 A->B->A）不会出现在 roots 中，必须通过全节点检查拦截。
	for _, n := range nodes {
		if n.ParentID == n.ID {
			return ErrCycleDetected
		}
		if state[n.ID] == 0 {
			if err := dfs(n, 1); err != nil {
				return err
			}
		}
	}
	return nil
}
