package dbx

import (
	"fmt"
	"strings"

	"gorm.io/gorm"
)

// Dialect 表示数据库方言标识。
type Dialect string

const (
	// DialectMySQL MySQL 方言。
	DialectMySQL Dialect = "mysql"
	// DialectPostgres PostgreSQL 方言。
	DialectPostgres Dialect = "postgres"
	// DialectSQLite SQLite 方言。
	DialectSQLite Dialect = "sqlite"
)

// FindInSet 返回参数化的跨库逗号分隔集合匹配 GORM Scope。
// 列名经过严格标识符白名单正则校验，值一律通过占位符绑定。
func FindInSet(dialect Dialect, col, val string) (func(*gorm.DB) *gorm.DB, error) {
	if !isSafeIdent(col) {
		return nil, ErrInvalidColumn
	}
	switch Dialect(strings.ToLower(string(dialect))) {
	case DialectMySQL:
		return func(db *gorm.DB) *gorm.DB {
			return db.Where(fmt.Sprintf("FIND_IN_SET(?, %s) > 0", col), val)
		}, nil
	case DialectPostgres:
		return func(db *gorm.DB) *gorm.DB {
			return db.Where(fmt.Sprintf("? = ANY(string_to_array(%s, ','))", col), val)
		}, nil
	case DialectSQLite:
		return func(db *gorm.DB) *gorm.DB {
			return db.Where(fmt.Sprintf("instr(',' || %s || ',', ',' || ? || ',') > 0", col), val)
		}, nil
	default:
		return nil, fmt.Errorf("dbx: unsupported dialect %q", dialect)
	}
}
