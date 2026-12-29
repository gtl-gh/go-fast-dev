package desensitize

import (
	"context"
	"encoding"
	"encoding/json"
	"reflect"
	"sync"
	"time"
)

var (
	timeType            = reflect.TypeOf(time.Time{})
	jsonMarshalerType   = reflect.TypeOf((*json.Marshaler)(nil)).Elem()
	textMarshalerType   = reflect.TypeOf((*encoding.TextMarshaler)(nil)).Elem()
	globalTypeMetaCache sync.Map // map[reflect.Type]*typeMeta
)

type fieldMeta struct {
	index int
	tag   TagSpec
	has   bool
}

type typeMeta struct {
	hasDesensitizeTag bool
	isLeaf            bool
	fields            []fieldMeta
}

// Desensitizer 执行带类型元数据缓存与 O(1) 快路径的 Copy-on-Write 脱敏。
// 并发安全：内部缓存使用 sync.Map，配置构建后不可变。
type Desensitizer struct {
	cfg Config
}

// New 创建 Desensitizer 实例。
func New(cfg Config) *Desensitizer {
	return &Desensitizer{cfg: cfg}
}

// NewDefault 创建默认启用的 Desensitizer 实例。
func NewDefault() *Desensitizer {
	return New(DefaultConfig())
}

// Process 对任意 DTO（struct/指针/slice/array/map）执行按需 CoW 脱敏。
// 当配置关闭、ctx 显式 Ignore 或目标类型不含任何 desensitize tag 时，直接原样返回（零拷贝）。
func (d *Desensitizer) Process(ctx context.Context, v any) any {
	if v == nil || !d.cfg.Enabled || IsIgnore(ctx) {
		return v
	}
	rv := reflect.ValueOf(v)
	rt := rv.Type()
	// O(1) 快路径：无任何脱敏字段的普通 DTO 原样直出，零分配。
	if !hasAnyDesensitizeTag(rt) {
		return v
	}
	out, changed := d.walkValue(ctx, rv)
	if !changed {
		return v
	}
	return out.Interface()
}

func (d *Desensitizer) walkValue(ctx context.Context, rv reflect.Value) (reflect.Value, bool) {
	if !rv.IsValid() {
		return rv, false
	}
	switch rv.Kind() {
	case reflect.Interface:
		if rv.IsNil() {
			return rv, false
		}
		inner := rv.Elem()
		if !hasAnyDesensitizeTag(inner.Type()) {
			return rv, false
		}
		nv, changed := d.walkValue(ctx, inner)
		if !changed {
			return rv, false
		}
		return nv, true

	case reflect.Pointer:
		if rv.IsNil() {
			return rv, false
		}
		elem := rv.Elem()
		if !hasAnyDesensitizeTag(elem.Type()) {
			return rv, false
		}
		nv, changed := d.walkValue(ctx, elem)
		if !changed {
			return rv, false
		}
		ptr := reflect.New(elem.Type())
		ptr.Elem().Set(nv)
		return ptr, true

	case reflect.Struct:
		meta := getTypeMeta(rv.Type())
		if meta.isLeaf || !meta.hasDesensitizeTag {
			return rv, false
		}
		var cp reflect.Value
		changed := false
		for _, fm := range meta.fields {
			fv := rv.Field(fm.index)
			if !fv.CanInterface() {
				continue
			}
			var nv reflect.Value
			var fChanged bool
			if fm.has && fv.Kind() == reflect.String {
				if d.isExempt(ctx, fm.tag) {
					continue
				}
				orig := fv.String()
				masked := Apply(fm.tag, orig)
				if masked != orig {
					nv = reflect.ValueOf(masked).Convert(fv.Type())
					fChanged = true
				}
			} else if fm.has && fv.Kind() == reflect.Pointer && fv.Type().Elem().Kind() == reflect.String && !fv.IsNil() {
				if d.isExempt(ctx, fm.tag) {
					continue
				}
				orig := fv.Elem().String()
				masked := Apply(fm.tag, orig)
				if masked != orig {
					p := reflect.New(fv.Type().Elem())
					p.Elem().SetString(masked)
					nv = p
					fChanged = true
				}
			} else {
				nv, fChanged = d.walkValue(ctx, fv)
			}
			if fChanged {
				if !changed {
					cp = reflect.New(rv.Type()).Elem()
					cp.Set(rv)
					changed = true
				}
				cp.Field(fm.index).Set(nv)
			}
		}
		if !changed {
			return rv, false
		}
		return cp, true

	case reflect.Slice:
		if rv.IsNil() || rv.Len() == 0 {
			return rv, false
		}
		if !hasAnyDesensitizeTag(rv.Type().Elem()) {
			return rv, false
		}
		var cp reflect.Value
		changed := false
		for i := 0; i < rv.Len(); i++ {
			nv, elemChanged := d.walkValue(ctx, rv.Index(i))
			if elemChanged {
				if !changed {
					cp = reflect.MakeSlice(rv.Type(), rv.Len(), rv.Len())
					reflect.Copy(cp, rv)
					changed = true
				}
				cp.Index(i).Set(nv)
			}
		}
		if !changed {
			return rv, false
		}
		return cp, true

	case reflect.Array:
		if rv.Len() == 0 || !hasAnyDesensitizeTag(rv.Type().Elem()) {
			return rv, false
		}
		var cp reflect.Value
		changed := false
		for i := 0; i < rv.Len(); i++ {
			nv, elemChanged := d.walkValue(ctx, rv.Index(i))
			if elemChanged {
				if !changed {
					cp = reflect.New(rv.Type()).Elem()
					cp.Set(rv)
					changed = true
				}
				cp.Index(i).Set(nv)
			}
		}
		if !changed {
			return rv, false
		}
		return cp, true

	case reflect.Map:
		if rv.IsNil() || rv.Len() == 0 {
			return rv, false
		}
		if !hasAnyDesensitizeTag(rv.Type().Elem()) {
			return rv, false
		}
		var cp reflect.Value
		changed := false
		iter := rv.MapRange()
		for iter.Next() {
			nv, elemChanged := d.walkValue(ctx, iter.Value())
			if elemChanged {
				if !changed {
					cp = reflect.MakeMapWithSize(rv.Type(), rv.Len())
					cIter := rv.MapRange()
					for cIter.Next() {
						cp.SetMapIndex(cIter.Key(), cIter.Value())
					}
					changed = true
				}
				cp.SetMapIndex(iter.Key(), nv)
			}
		}
		if !changed {
			return rv, false
		}
		return cp, true

	default:
		return rv, false
	}
}

func (d *Desensitizer) isExempt(ctx context.Context, spec TagSpec) bool {
	if spec.IsNonExemptable() {
		return false
	}
	if len(spec.Roles) == 0 && len(spec.Perms) == 0 {
		return false
	}
	// Fail-Closed：未注入 ExemptChecker 时一律强制脱敏。
	if d.cfg.ExemptChecker == nil {
		return false
	}
	return d.cfg.ExemptChecker(ctx, spec.Roles, spec.Perms)
}

func hasAnyDesensitizeTag(rt reflect.Type) bool {
	if rt == nil {
		return false
	}
	for rt.Kind() == reflect.Pointer || rt.Kind() == reflect.Slice || rt.Kind() == reflect.Array {
		rt = rt.Elem()
	}
	switch rt.Kind() {
	case reflect.Interface:
		// any/interface{} 动态类型无法在静态层断定无 tag，必须保守深入检查。
		return true
	case reflect.Map:
		return hasAnyDesensitizeTag(rt.Elem())
	case reflect.Struct:
		return getTypeMeta(rt).hasDesensitizeTag
	default:
		return false
	}
}

func getTypeMeta(rt reflect.Type) *typeMeta {
	if cached, ok := globalTypeMetaCache.Load(rt); ok {
		return cached.(*typeMeta)
	}
	meta := buildTypeMeta(rt, map[reflect.Type]bool{})
	actual, _ := globalTypeMetaCache.LoadOrStore(rt, meta)
	return actual.(*typeMeta)
}

func buildTypeMeta(rt reflect.Type, visiting map[reflect.Type]bool) *typeMeta {
	if cached, ok := globalTypeMetaCache.Load(rt); ok {
		return cached.(*typeMeta)
	}
	if isLeafType(rt) {
		m := &typeMeta{isLeaf: true, hasDesensitizeTag: false}
		globalTypeMetaCache.Store(rt, m)
		return m
	}
	// 防止自引用递归结构体导致元数据构建栈溢出。
	if visiting[rt] {
		return &typeMeta{hasDesensitizeTag: true}
	}
	visiting[rt] = true
	defer delete(visiting, rt)

	m := &typeMeta{fields: make([]fieldMeta, 0, rt.NumField())}
	for i := 0; i < rt.NumField(); i++ {
		sf := rt.Field(i)
		if !sf.IsExported() {
			continue
		}
		rawTag := sf.Tag.Get("desensitize")
		if spec, ok := ParseTag(rawTag); ok {
			m.hasDesensitizeTag = true
			m.fields = append(m.fields, fieldMeta{index: i, tag: spec, has: true})
			continue
		}
		if fieldTypeMayContainTag(sf.Type, visiting) {
			m.hasDesensitizeTag = true
			m.fields = append(m.fields, fieldMeta{index: i})
		}
	}
	globalTypeMetaCache.Store(rt, m)
	return m
}

func fieldTypeMayContainTag(rt reflect.Type, visiting map[reflect.Type]bool) bool {
	for rt.Kind() == reflect.Pointer || rt.Kind() == reflect.Slice || rt.Kind() == reflect.Array {
		rt = rt.Elem()
	}
	switch rt.Kind() {
	case reflect.Interface:
		return true
	case reflect.Map:
		return fieldTypeMayContainTag(rt.Elem(), visiting)
	case reflect.Struct:
		return buildTypeMeta(rt, visiting).hasDesensitizeTag
	default:
		return false
	}
}

func isLeafType(rt reflect.Type) bool {
	if rt == timeType {
		return true
	}
	ptrType := reflect.PointerTo(rt)
	// time.Time 与实现了自定义 JSON/Text 序列化的类型视为叶子节点，避免反射破坏内部未导出字段。
	return rt.Implements(jsonMarshalerType) || ptrType.Implements(jsonMarshalerType) ||
		rt.Implements(textMarshalerType) || ptrType.Implements(textMarshalerType)
}
