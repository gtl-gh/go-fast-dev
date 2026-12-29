package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/gtl-gh/go-fast-dev/errx"
)

var pageSizeAliases = map[string]struct{}{
	"pagesize":  {},
	"page_size": {},
	"size":      {},
	"limit":     {},
}

var (
	errInvalidPageSize = errors.New("invalid page size")
	errPageSizeTooBig  = errors.New("page size exceeds limit")
)

// ReadPageSizeGuard 仅对 Level == READ 的路由强制校验分页参数 ∈ [1, maxPageSize]。
// 同时校验 Query（含全部多值参数）与（若为 JSON 请求）递归遍历任意层级的 JSON Body（UseNumber 防溢出截断）。
func ReadPageSizeGuard(defaultMaxPageSize int, defaultPolicy PageSizePolicy) gin.HandlerFunc {
	if defaultMaxPageSize <= 0 {
		defaultMaxPageSize = 50
	}
	if defaultPolicy == "" {
		defaultPolicy = PageSizeReject
	}
	return func(c *gin.Context) {
		p, ok := GetRoutePolicy(c)
		if !ok || p.Level != LevelRead {
			c.Next()
			return
		}
		maxSize := p.MaxPageSize
		if maxSize <= 0 {
			maxSize = defaultMaxPageSize
		}
		policy := p.PageSizePolicy
		if policy == "" {
			policy = defaultPolicy
		}

		if err := checkQueryPageSize(c, maxSize, policy); err != nil {
			errx.RespondError(c, errx.ErrBadRequest.WithStatus(http.StatusBadRequest).WithMessage("分页参数不合法或超出上限"), nil)
			return
		}
		if IsJSONMediaType(c.GetHeader("Content-Type")) {
			if body, ok := CachedBody(c); ok && len(body) > 0 {
				newBody, changed, err := inspectJSONPageSize(body, maxSize, policy)
				if err != nil {
					errx.RespondError(c, errx.ErrBadRequest.WithStatus(http.StatusBadRequest).WithMessage("分页参数不合法或超出上限"), nil)
					return
				}
				if changed {
					c.Set(cachedBodyCtxKey, newBody)
					c.Request.Body = io.NopCloser(bytes.NewReader(newBody))
				}
			}
		}
		c.Next()
	}
}

func checkQueryPageSize(c *gin.Context, maxSize int, policy PageSizePolicy) error {
	q := c.Request.URL.Query()
	changed := false
	for k, vals := range q {
		if _, isAlias := pageSizeAliases[strings.ToLower(k)]; !isAlias {
			continue
		}
		for i, raw := range vals {
			n, err := parseStrictPositiveInt(raw)
			if err != nil {
				return errInvalidPageSize
			}
			if n > maxSize {
				if policy == PageSizeClamp {
					vals[i] = strconv.Itoa(maxSize)
					changed = true
					continue
				}
				return errPageSizeTooBig
			}
		}
	}
	if changed {
		c.Request.URL.RawQuery = q.Encode()
	}
	return nil
}

func inspectJSONPageSize(raw []byte, maxSize int, policy PageSizePolicy) ([]byte, bool, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var root any
	if err := dec.Decode(&root); err != nil {
		// 非法 JSON 交给后续绑定器返回 400。
		return raw, false, nil
	}
	changed, err := walkJSONPageSize(root, maxSize, policy, 0)
	if err != nil {
		return nil, false, err
	}
	if !changed {
		return raw, false, nil
	}
	out, err := json.Marshal(root)
	if err != nil {
		return nil, false, err
	}
	return out, true, nil
}

func walkJSONPageSize(node any, maxSize int, policy PageSizePolicy, depth int) (bool, error) {
	if depth > 32 {
		return false, errInvalidPageSize
	}
	changed := false
	switch v := node.(type) {
	case map[string]any:
		for k, val := range v {
			if _, isAlias := pageSizeAliases[strings.ToLower(k)]; isAlias {
				n, err := parseJSONPageSize(val)
				if err != nil {
					return false, err
				}
				if n > maxSize {
					if policy == PageSizeClamp {
						v[k] = maxSize
						changed = true
					} else {
						return false, errPageSizeTooBig
					}
				}
				continue
			}
			c, err := walkJSONPageSize(val, maxSize, policy, depth+1)
			if err != nil {
				return false, err
			}
			if c {
				changed = true
			}
		}
	case []any:
		for _, item := range v {
			c, err := walkJSONPageSize(item, maxSize, policy, depth+1)
			if err != nil {
				return false, err
			}
			if c {
				changed = true
			}
		}
	}
	return changed, nil
}

func parseJSONPageSize(val any) (int, error) {
	switch n := val.(type) {
	case json.Number:
		return parseStrictPositiveInt(n.String())
	case string:
		return parseStrictPositiveInt(n)
	case nil:
		return 0, errInvalidPageSize
	default:
		return 0, errInvalidPageSize
	}
}

func parseStrictPositiveInt(raw string) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, errInvalidPageSize
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || v <= 0 || v > math.MaxInt32 {
		return 0, errInvalidPageSize
	}
	return int(v), nil
}
