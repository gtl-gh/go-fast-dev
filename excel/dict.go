package excel

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/gtl-gh/go-fast-dev/treex"
)

// DictLoader 按字典类型返回 value -> label 映射。
type DictLoader func(dictType string) (map[string]string, error)

// DictCache 是请求级字典缓存，消除导出/导入逐行查库 N+1 并修复多值字典首轮匹配即返回的 Bug。
// 非并发安全（仅限单次导入/导出请求内使用）。
type DictCache struct {
	loader  DictLoader
	val2lbl map[string]map[string]string
	lbl2val map[string]map[string]string
}

// NewDictCache 创建请求级字典缓存。
func NewDictCache(loader DictLoader) *DictCache {
	return &DictCache{
		loader:  loader,
		val2lbl: make(map[string]map[string]string),
		lbl2val: make(map[string]map[string]string),
	}
}

func (c *DictCache) ensure(dictType string) (map[string]string, map[string]string, error) {
	if m, ok := c.val2lbl[dictType]; ok {
		return m, c.lbl2val[dictType], nil
	}
	if c.loader == nil {
		return nil, nil, nil
	}
	raw, err := c.loader(dictType)
	if err != nil {
		return nil, nil, err
	}
	rev := make(map[string]string, len(raw))
	for k, v := range raw {
		rev[v] = k
	}
	c.val2lbl[dictType] = raw
	c.lbl2val[dictType] = rev
	return raw, rev, nil
}

// ToLabel 将单值或多值（逗号分隔）字典值全量转换为标签（以逗号拼接）。
func (c *DictCache) ToLabel(dictType, rawValue string) (string, error) {
	if rawValue == "" || dictType == "" {
		return rawValue, nil
	}
	v2l, _, err := c.ensure(dictType)
	if err != nil || len(v2l) == 0 {
		return rawValue, err
	}
	parts := strings.Split(rawValue, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if lbl, ok := v2l[p]; ok {
			out = append(out, lbl)
		} else {
			out = append(out, p)
		}
	}
	return strings.Join(out, ","), nil
}

// ToValue 将单值或多值标签全量反向转换为字典值，任一子项非法则返回 error。
func (c *DictCache) ToValue(dictType, rawLabel string) (string, error) {
	if rawLabel == "" || dictType == "" {
		return rawLabel, nil
	}
	_, l2v, err := c.ensure(dictType)
	if err != nil || len(l2v) == 0 {
		return rawLabel, err
	}
	parts := strings.Split(rawLabel, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		val, ok := l2v[p]
		if !ok {
			return "", fmt.Errorf("excel: unknown dict label %q for %s", p, dictType)
		}
		out = append(out, val)
	}
	return strings.Join(out, ","), nil
}

// TreeDictPathToID 借助 treex.BuildPathMap 将 "根/子/叶" 树形字典路径映射为节点 ID。
func TreeDictPathToID[T any, ID comparable](roots []*treex.Node[T, ID], sep string, label func(T) string, path string) (ID, bool) {
	var zero ID
	m := treex.BuildPathMap(roots, sep, label)
	node, ok := m[strings.TrimSpace(path)]
	if !ok || node == nil {
		return zero, false
	}
	return node.ID, true
}

// ParseBigIntCompat 兼容文本型与数值型（含科学计数法）大整数回读，避免 GetCellValue 格式异常返回空。
func ParseBigIntCompat(raw string) (int64, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, fmt.Errorf("excel: empty integer cell")
	}
	if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
		return n, nil
	}
	f, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, err
	}
	return int64(f), nil
}
