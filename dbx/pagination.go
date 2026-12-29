package dbx

import (
	"fmt"

	"gorm.io/gorm"
)

// OffsetPageQuery 描述偏移分页与白名单排序请求。
type OffsetPageQuery struct {
	Page            int
	PageSize        int
	DefaultPageSize int
	MaxPageSize     int
	SortBy          string
	Dir             SortDir
	DefaultSortCol  string
	PKCol           string
	AllowedSortCols map[string]string
}

// NormalizeOffsetPage 将 Page 与 PageSize 归一化至合法闭区间。
func NormalizeOffsetPage(page, pageSize, defaultSize, maxSize int) (int, int) {
	if defaultSize <= 0 {
		defaultSize = 20
	}
	if maxSize <= 0 {
		maxSize = 100
	}
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = defaultSize
	}
	if pageSize > maxSize {
		pageSize = maxSize
	}
	return page, pageSize
}

// ApplyOffsetPage 返回应用了分页上限与白名单排序的 GORM Scope。
// 指定的 SortBy 不在白名单时显式返回 ErrInvalidSortCol，绝不直接拼接外部列名。
func ApplyOffsetPage(q OffsetPageQuery) (func(*gorm.DB) *gorm.DB, int, int, error) {
	page, size := NormalizeOffsetPage(q.Page, q.PageSize, q.DefaultPageSize, q.MaxPageSize)

	sortCol := ""
	if q.SortBy != "" {
		var err error
		sortCol, err = resolveWhitelistCol(q.SortBy, q.AllowedSortCols)
		if err != nil {
			return nil, 0, 0, err
		}
	} else if q.DefaultSortCol != "" {
		if !isSafeIdent(q.DefaultSortCol) {
			return nil, 0, 0, ErrInvalidColumn
		}
		sortCol = q.DefaultSortCol
	}

	pkCol := q.PKCol
	if pkCol != "" && !isSafeIdent(pkCol) {
		return nil, 0, 0, ErrInvalidColumn
	}
	dir := normalizeDir(q.Dir)

	scope := func(db *gorm.DB) *gorm.DB {
		if sortCol != "" {
			if pkCol != "" && pkCol != sortCol {
				db = db.Order(fmt.Sprintf("%s %s, %s %s", sortCol, dir, pkCol, dir))
			} else {
				db = db.Order(fmt.Sprintf("%s %s", sortCol, dir))
			}
		}
		return db.Offset((page - 1) * size).Limit(size)
	}
	return scope, page, size, nil
}
