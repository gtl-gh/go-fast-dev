package testutil

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// NewSQLiteDB 创建基于纯 Go modernc.org/sqlite 的隔离内存数据库（零 CGO）。
// 使用唯一共享内存 DSN 支持同用例内的并发连接测试，并在测试结束时关闭连接池。
func NewSQLiteDB(t *testing.T) *gorm.DB {
	t.Helper()
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		t.Fatalf("generate sqlite dsn random suffix: %v", err)
	}
	dsn := fmt.Sprintf("file:mem_%s?mode=memory&cache=shared", hex.EncodeToString(buf[:]))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("open in-memory sqlite: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("get underlying sql.DB: %v", err)
	}
	// SQLite 内存共享模式单写连接更稳定，避免并发写入锁冲突干扰业务断言。
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() {
		_ = sqlDB.Close()
	})
	return db
}
