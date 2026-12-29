package dbx

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"

	"github.com/gtl-gh/go-fast-dev/internal/testutil"
)

type dbxRecord struct {
	ID        string `gorm:"primaryKey;size:36"`
	CreatedAt int64  `gorm:"index:idx_created_id"`
	Title     string `gorm:"size:64"`
	Tags      string `gorm:"size:128"`
	DeletedAt gorm.DeletedAt
}

func TestUUIDv7MonotonicWithRollbackAndConcurrency(t *testing.T) {
	base := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	clk := testutil.NewFakeClock(base)
	gen := NewUUIDv7Generator(clk.Now)

	prev := ""
	for i := 0; i < 5000; i++ {
		if i == 1000 {
			// 模拟时钟回拨 1 秒，仍须严格单调递增不撞号。
			clk.Advance(-time.Second)
		}
		if i == 3000 {
			clk.Advance(2 * time.Second)
		}
		id := gen.New()
		if len(id) != 36 || id[14] != '7' {
			t.Fatalf("invalid uuidv7 format: %q", id)
		}
		if id <= prev {
			t.Fatalf("uuidv7 not monotonic at %d: prev=%s curr=%s", i, prev, id)
		}
		prev = id
	}

	// 并发 10 协程共生成 5,000 个 UUID，验证零重复。
	const workers = 10
	const perWorker = 500
	results := make(chan string, workers*perWorker)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for i := 0; i < perWorker; i++ {
				results <- gen.New()
			}
		}()
	}
	close(start)
	wg.Wait()
	close(results)

	seen := make(map[string]struct{}, workers*perWorker)
	for id := range results {
		if _, dup := seen[id]; dup {
			t.Fatalf("duplicate uuidv7 generated: %s", id)
		}
		seen[id] = struct{}{}
	}
	if len(NewUUIDv7()) != 36 {
		t.Fatalf("default NewUUIDv7 returned unexpected length")
	}
}

func TestCursorAndOffsetPagination(t *testing.T) {
	db := testutil.NewSQLiteDB(t)
	if err := db.AutoMigrate(&dbxRecord{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	// 故意制造相同 CreatedAt 的记录，验证主键 Tie-Breaker 不会漏数据。
	rows := []dbxRecord{
		{ID: "0190-a", CreatedAt: 100, Title: "a", Tags: "1,2,3"},
		{ID: "0190-b", CreatedAt: 100, Title: "b", Tags: "2,4"},
		{ID: "0190-c", CreatedAt: 100, Title: "c", Tags: "10,20"},
		{ID: "0190-d", CreatedAt: 200, Title: "d", Tags: "1,20"},
		{ID: "0190-e", CreatedAt: 200, Title: "e", Tags: "3"},
	}
	if err := db.Create(&rows).Error; err != nil {
		t.Fatalf("seed: %v", err)
	}

	allowed := map[string]string{"createdAt": "created_at"}
	var collected []string
	cursor := ""
	for page := 0; page < 10; page++ {
		scope, limit, err := ApplyCursorScope(CursorQuery{
			Cursor:          cursor,
			Limit:           2,
			MaxLimit:        5,
			SortCol:         "createdAt",
			PKCol:           "id",
			Dir:             SortDesc,
			AllowedSortCols: allowed,
		})
		if err != nil {
			t.Fatalf("ApplyCursorScope failed: %v", err)
		}
		var batch []dbxRecord
		if err := db.Scopes(scope).Find(&batch).Error; err != nil {
			t.Fatalf("query failed: %v", err)
		}
		hasMore := len(batch) > limit
		if hasMore {
			batch = batch[:limit]
		}
		for _, r := range batch {
			collected = append(collected, r.ID)
		}
		if !hasMore {
			break
		}
		last := batch[len(batch)-1]
		cursor, err = EncodeCursor("created_at", SortDesc, last.CreatedAt, last.ID)
		if err != nil {
			t.Fatalf("EncodeCursor failed: %v", err)
		}
	}
	want := "0190-e,0190-d,0190-c,0190-b,0190-a"
	if strings.Join(collected, ",") != want {
		t.Fatalf("cursor traversal mismatch: got %v, want %s", collected, want)
	}

	// 越界游标必须返回空页而非退回第 1 页。
	pastCursor, err := EncodeCursor("created_at", SortDesc, int64(1), "0000")
	if err != nil {
		t.Fatalf("EncodeCursor: %v", err)
	}
	scope, _, err := ApplyCursorScope(CursorQuery{
		Cursor: pastCursor, Limit: 2, SortCol: "createdAt", PKCol: "id", Dir: SortDesc, AllowedSortCols: allowed,
	})
	if err != nil {
		t.Fatalf("ApplyCursorScope: %v", err)
	}
	var empty []dbxRecord
	if err := db.Scopes(scope).Find(&empty).Error; err != nil {
		t.Fatalf("query: %v", err)
	}
	if len(empty) != 0 {
		t.Fatalf("expected empty page beyond cursor, got %d rows", len(empty))
	}

	// 非白名单列名与篡改游标必须被拒绝。
	if _, _, err := ApplyCursorScope(CursorQuery{SortCol: "id; DROP TABLE users", AllowedSortCols: allowed}); !errors.Is(err, ErrInvalidSortCol) {
		t.Fatalf("expected ErrInvalidSortCol, got %v", err)
	}
	if _, _, err := ApplyCursorScope(CursorQuery{Cursor: "not-valid-base64!!!", SortCol: "createdAt", AllowedSortCols: allowed}); !errors.Is(err, ErrInvalidCursor) {
		t.Fatalf("expected ErrInvalidCursor, got %v", err)
	}
	if _, err := EncodeCursor("created_at", SortDesc, 3.14, "x"); err == nil {
		t.Fatalf("expected float64 cursor value to be rejected")
	}

	// 偏移分页上限与白名单校验。
	offScope, p, s, err := ApplyOffsetPage(OffsetPageQuery{
		Page: -1, PageSize: 9999, DefaultPageSize: 10, MaxPageSize: 50, SortBy: "createdAt", PKCol: "id", Dir: SortAsc, AllowedSortCols: allowed,
	})
	if err != nil || p != 1 || s != 50 {
		t.Fatalf("unexpected offset normalization: p=%d s=%d err=%v", p, s, err)
	}
	var all []dbxRecord
	if err := db.Scopes(offScope).Find(&all).Error; err != nil || len(all) != 5 {
		t.Fatalf("offset query failed: len=%d err=%v", len(all), err)
	}
	if _, _, _, err := ApplyOffsetPage(OffsetPageQuery{SortBy: "secret_col", AllowedSortCols: allowed}); !errors.Is(err, ErrInvalidSortCol) {
		t.Fatalf("expected ErrInvalidSortCol, got %v", err)
	}
}

func TestTransactionAfterCommit(t *testing.T) {
	db := testutil.NewSQLiteDB(t)
	if err := db.AutoMigrate(&dbxRecord{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	// 非事务 ctx 下立即执行。
	imm := 0
	AfterCommit(context.Background(), func() { imm++ })
	if imm != 1 {
		t.Fatalf("expected immediate execution outside tx")
	}

	// 回滚绝不触发 AfterCommit。
	rolled := false
	err := Transaction(context.Background(), db, func(txCtx context.Context, tx *gorm.DB) error {
		AfterCommit(txCtx, func() { rolled = true })
		return errors.New("abort tx")
	})
	if err == nil || rolled {
		t.Fatalf("hook must not run on rollback: err=%v rolled=%v", err, rolled)
	}

	// 提交按注册顺序触发。
	var order []int
	err = Transaction(context.Background(), db, func(txCtx context.Context, tx *gorm.DB) error {
		AfterCommit(txCtx, func() { order = append(order, 1) })
		if err := tx.Create(&dbxRecord{ID: "tx-1", Title: "ok"}).Error; err != nil {
			return err
		}
		AfterCommit(txCtx, func() { order = append(order, 2) })
		if len(order) != 0 {
			t.Fatalf("hooks fired before commit: %v", order)
		}
		return nil
	})
	if err != nil || len(order) != 2 || order[0] != 1 || order[1] != 2 {
		t.Fatalf("unexpected after commit order: %v err=%v", order, err)
	}
}

func TestSQLLoggerIgnoreTablesAndSanitize(t *testing.T) {
	var buf bytes.Buffer
	l := NewSQLLogger(slog.New(slog.NewTextHandler(&buf, nil)), SQLLogConfig{
		SlowThreshold: 1 * time.Nanosecond,
		MaxSQLBytes:   80,
		IgnoreTables:  []string{"audit_log"},
	})
	l = l.LogMode(gormlogger.Info).(*SQLLogger)

	// 字符串字面量包含被忽略表名时，不能误跳过业务表 users 的慢 SQL 日志。
	l.Trace(context.Background(), time.Now().Add(-time.Second), func() (string, int64) {
		return "SELECT * FROM users WHERE note = 'audit_log secret_password'", 1
	}, nil)
	out := buf.String()
	if !strings.Contains(out, "users") {
		t.Fatalf("expected users slow sql to be logged, got %q", out)
	}
	if strings.Contains(out, "secret_password") {
		t.Fatalf("literal secret leaked in sql log: %q", out)
	}

	// 真正查询 audit_log 表应被忽略。
	buf.Reset()
	l.Trace(context.Background(), time.Now().Add(-time.Second), func() (string, int64) {
		return "INSERT INTO audit_log (msg) VALUES ('hello')", 1
	}, nil)
	if buf.Len() != 0 {
		t.Fatalf("expected audit_log to be ignored, got %q", buf.String())
	}

	// 错误日志应被记录且超长截断。
	buf.Reset()
	l.Trace(context.Background(), time.Now(), func() (string, int64) {
		return "SELECT " + strings.Repeat("a", 200) + " FROM users", 0
	}, errors.New("boom"))
	if !strings.Contains(buf.String(), "...(truncated)") {
		t.Fatalf("expected truncation marker, got %q", buf.String())
	}
}

func TestUnscopedAndFindInSet(t *testing.T) {
	db := testutil.NewSQLiteDB(t)
	if err := db.AutoMigrate(&dbxRecord{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	rec := dbxRecord{ID: "u-1", Title: "soft", Tags: "1,2,10"}
	if err := db.Create(&rec).Error; err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := db.Delete(&rec).Error; err != nil {
		t.Fatalf("soft delete: %v", err)
	}

	var count int64
	db.Model(&dbxRecord{}).Scopes(UnscopedScope(context.Background())).Count(&count)
	if count != 0 {
		t.Fatalf("expected 0 without unscoped ctx, got %d", count)
	}
	db.Model(&dbxRecord{}).Scopes(UnscopedScope(WithUnscoped(context.Background()))).Count(&count)
	if count != 1 {
		t.Fatalf("expected 1 with unscoped ctx, got %d", count)
	}

	scope, err := FindInSet(DialectSQLite, "tags", "1")
	if err != nil {
		t.Fatalf("FindInSet sqlite: %v", err)
	}
	var matched []dbxRecord
	db.Scopes(UnscopedScope(WithUnscoped(context.Background())), scope).Find(&matched)
	if len(matched) != 1 || matched[0].ID != "u-1" {
		t.Fatalf("unexpected FindInSet match: %+v", matched)
	}
	// 不应把 "10" 误匹配为 "1"。
	scope2, _ := FindInSet(DialectSQLite, "tags", "20")
	matched = nil
	db.Scopes(UnscopedScope(WithUnscoped(context.Background())), scope2).Find(&matched)
	if len(matched) != 0 {
		t.Fatalf("expected no match for 20, got %+v", matched)
	}
	if _, err := FindInSet(DialectMySQL, "tags; DROP TABLE x", "1"); !errors.Is(err, ErrInvalidColumn) {
		t.Fatalf("expected ErrInvalidColumn, got %v", err)
	}
	if _, err := FindInSet(DialectPostgres, "tags", "1"); err != nil {
		t.Fatalf("FindInSet postgres: %v", err)
	}
	if _, err := FindInSet(Dialect("oracle"), "tags", "1"); err == nil {
		t.Fatalf("expected unsupported dialect error")
	}
}
