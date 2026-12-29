package dbx

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"

	"gorm.io/gorm"
)

// 预定义游标与分页错误哨兵。
var (
	ErrInvalidCursor  = errors.New("dbx: invalid cursor token")
	ErrInvalidSortCol = errors.New("dbx: sort column not in whitelist")
	ErrInvalidColumn  = errors.New("dbx: invalid sql identifier")
)

var sqlIdentRe = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*(\.[a-zA-Z_][a-zA-Z0-9_]*)?$`)

// SortDir 描述排序方向。
type SortDir string

const (
	// SortAsc 升序。
	SortAsc SortDir = "ASC"
	// SortDesc 降序。
	SortDesc SortDir = "DESC"
)

// CursorToken 是经过 Base64URL 编码的不透明游标载荷。
// 强制携带排序列与主键 Tie-Breaker 的精确值与类型标签，杜绝 float64 精度丢失与跨列重放。
type CursorToken struct {
	SortCol  string `json:"sc"`
	Dir      string `json:"d"`
	SortType string `json:"st"` // "str" | "int"
	SortVal  string `json:"sv"`
	PKType   string `json:"pt"` // "str" | "int"
	PKVal    string `json:"pv"`
}

// CursorQuery 描述一次带主键 Tie-Breaker 的行值游标查询请求。
type CursorQuery struct {
	Cursor          string
	Limit           int
	MaxLimit        int
	SortCol         string
	PKCol           string
	Dir             SortDir
	AllowedSortCols map[string]string // 前端逻辑列名 -> 安全 DB 列名
}

// EncodeCursor 将排序键值与主键键值编码为不透明 Base64URL JSON 游标。
// 仅接受 string、int、int64、uint64 类型，拒绝任意其他类型以防 float64 静默失真。
func EncodeCursor(sortCol string, dir SortDir, sortVal any, pkVal any) (string, error) {
	if !isSafeIdent(sortCol) {
		return "", ErrInvalidColumn
	}
	d := normalizeDir(dir)
	st, sv, err := encodeCursorValue(sortVal)
	if err != nil {
		return "", fmt.Errorf("encode sort value: %w", err)
	}
	pt, pv, err := encodeCursorValue(pkVal)
	if err != nil {
		return "", fmt.Errorf("encode pk value: %w", err)
	}
	tok := CursorToken{
		SortCol:  sortCol,
		Dir:      string(d),
		SortType: st,
		SortVal:  sv,
		PKType:   pt,
		PKVal:    pv,
	}
	raw, err := json.Marshal(tok)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// DecodeCursor 解析并严格校验不透明游标，返回解码后的排序值与主键值。
func DecodeCursor(encoded string) (*CursorToken, any, any, error) {
	if encoded == "" || len(encoded) > 1024 {
		return nil, nil, nil, ErrInvalidCursor
	}
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return nil, nil, nil, ErrInvalidCursor
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var tok CursorToken
	if err := dec.Decode(&tok); err != nil {
		return nil, nil, nil, ErrInvalidCursor
	}
	// 确保无尾随多余 JSON token。
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return nil, nil, nil, ErrInvalidCursor
	}
	if !isSafeIdent(tok.SortCol) {
		return nil, nil, nil, ErrInvalidCursor
	}
	if tok.Dir != string(SortAsc) && tok.Dir != string(SortDesc) {
		return nil, nil, nil, ErrInvalidCursor
	}
	sv, err := decodeCursorValue(tok.SortType, tok.SortVal)
	if err != nil {
		return nil, nil, nil, ErrInvalidCursor
	}
	pv, err := decodeCursorValue(tok.PKType, tok.PKVal)
	if err != nil {
		return nil, nil, nil, ErrInvalidCursor
	}
	return &tok, sv, pv, nil
}

// ApplyCursorScope 返回应用了白名单排序、行值游标条件与 Limit+1 的 GORM Scope。
// 当游标解码失败或排序列不在白名单中时，显式返回 error，绝不退回无条件第 1 页。
func ApplyCursorScope(q CursorQuery) (func(*gorm.DB) *gorm.DB, int, error) {
	maxLimit := q.MaxLimit
	if maxLimit <= 0 {
		maxLimit = 100
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > maxLimit {
		limit = maxLimit
	}

	sortCol, err := resolveWhitelistCol(q.SortCol, q.AllowedSortCols)
	if err != nil {
		return nil, 0, err
	}
	pkCol := q.PKCol
	if pkCol == "" {
		pkCol = "id"
	}
	if !isSafeIdent(pkCol) {
		return nil, 0, ErrInvalidColumn
	}
	dir := normalizeDir(q.Dir)

	var (
		hasCursor bool
		sortVal   any
		pkVal     any
	)
	if q.Cursor != "" {
		tok, sv, pv, err := DecodeCursor(q.Cursor)
		if err != nil {
			return nil, 0, err
		}
		if tok.SortCol != sortCol || tok.Dir != string(dir) {
			return nil, 0, ErrInvalidCursor
		}
		hasCursor = true
		sortVal = sv
		pkVal = pv
	}

	op := "<"
	if dir == SortAsc {
		op = ">"
	}

	scope := func(db *gorm.DB) *gorm.DB {
		if hasCursor {
			// 行值比较配合复合索引 (sort_col, pk_col) 走单次范围扫描，杜绝 OR 破坏索引与重复值漏行。
			db = db.Where(fmt.Sprintf("(%s, %s) %s (?, ?)", sortCol, pkCol, op), sortVal, pkVal)
		}
		return db.Order(fmt.Sprintf("%s %s, %s %s", sortCol, dir, pkCol, dir)).Limit(limit + 1)
	}
	return scope, limit, nil
}

func encodeCursorValue(v any) (string, string, error) {
	switch val := v.(type) {
	case string:
		return "str", val, nil
	case int:
		return "int", strconv.FormatInt(int64(val), 10), nil
	case int64:
		return "int", strconv.FormatInt(val, 10), nil
	case uint64:
		return "uint", strconv.FormatUint(val, 10), nil
	default:
		return "", "", fmt.Errorf("unsupported cursor value type %T", v)
	}
}

func decodeCursorValue(typ, raw string) (any, error) {
	switch typ {
	case "str":
		return raw, nil
	case "int":
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return nil, err
		}
		return n, nil
	case "uint":
		n, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			return nil, err
		}
		return n, nil
	default:
		return nil, ErrInvalidCursor
	}
}

func resolveWhitelistCol(logical string, allowed map[string]string) (string, error) {
	if len(allowed) == 0 {
		return "", ErrInvalidSortCol
	}
	mapped, ok := allowed[logical]
	if !ok || !isSafeIdent(mapped) {
		return "", ErrInvalidSortCol
	}
	return mapped, nil
}

func normalizeDir(dir SortDir) SortDir {
	if strings.EqualFold(string(dir), string(SortAsc)) {
		return SortAsc
	}
	return SortDesc
}

func isSafeIdent(ident string) bool {
	return ident != "" && sqlIdentRe.MatchString(ident)
}
