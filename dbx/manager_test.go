package dbx

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"
	"gorm.io/gorm"
	"gorm.io/plugin/dbresolver"
)

type mgrTestItem struct {
	ID   int64  `gorm:"primaryKey"`
	Name string `gorm:"size:64"`
}

func (mgrTestItem) TableName() string { return "mgr_test_items" }

func TestManagerDefaultAndNamedDatasources(t *testing.T) {
	dir := t.TempDir()
	primaryDSN := filepath.Join(dir, "primary.db")
	analyticsDSN := filepath.Join(dir, "analytics.db")

	m, err := NewManager(MultiDBConfig{
		Default: DatasourceConfig{
			Driver:          "sqlite",
			Source:          primaryDSN,
			MaxIdleConns:    2,
			MaxOpenConns:    5,
			ConnMaxIdleTime: 30,
			ConnMaxLifeTime: 60,
		},
		Datasources: map[string]DatasourceConfig{
			"analytics": {
				Driver: "sqlite",
				Source: analyticsDSN,
			},
		},
	})
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}
	t.Cleanup(func() { _ = m.Close(context.Background()) })

	// Names 返回排序后的名称列表。
	names := m.Names()
	if len(names) != 2 || names[0] != "analytics" || names[1] != "default" {
		t.Fatalf("unexpected Names: %v", names)
	}

	def := m.Default()
	if def == nil {
		t.Fatal("Default() returned nil")
	}
	if err := def.AutoMigrate(&mgrTestItem{}); err != nil {
		t.Fatal(err)
	}
	analytics, err := m.WithContext(context.Background(), "analytics")
	if err != nil {
		t.Fatalf("Get analytics failed: %v", err)
	}
	if err := analytics.AutoMigrate(&mgrTestItem{}); err != nil {
		t.Fatal(err)
	}

	if err := def.Create(&mgrTestItem{ID: 1, Name: "from-default"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := analytics.Create(&mgrTestItem{ID: 2, Name: "from-analytics"}).Error; err != nil {
		t.Fatal(err)
	}

	var defRows, anaRows []mgrTestItem
	if err := def.Find(&defRows).Error; err != nil {
		t.Fatal(err)
	}
	if err := analytics.Find(&anaRows).Error; err != nil {
		t.Fatal(err)
	}
	if len(defRows) != 1 || defRows[0].Name != "from-default" {
		t.Fatalf("default rows mismatch: %+v", defRows)
	}
	if len(anaRows) != 1 || anaRows[0].Name != "from-analytics" {
		t.Fatalf("analytics rows mismatch: %+v", anaRows)
	}

	if _, err := m.Get("missing"); !errors.Is(err, ErrDatasourceNotFound) {
		t.Fatalf("expected ErrDatasourceNotFound, got %v", err)
	}
	if got, err := m.Get(""); err != nil || got != def {
		t.Fatalf("Get(\"\") should return default db, got (%v, %v)", got, err)
	}
	if errs := m.Ping(context.Background()); len(errs) != 0 {
		t.Fatalf("expected empty ping errors, got %v", errs)
	}

	// 并发安全读取。
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := m.Get("analytics"); err != nil {
				t.Errorf("concurrent Get failed: %v", err)
			}
			_ = m.Names()
		}()
	}
	wg.Wait()

	// 幂等关闭。
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := m.Close(ctx); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if err := m.Close(ctx); err != nil {
		t.Fatalf("second Close failed: %v", err)
	}
	if m.Default() != nil {
		t.Fatal("expected nil Default() after Close")
	}
}

func TestManagerReplicaReadWriteSplitting(t *testing.T) {
	dir := t.TempDir()
	primaryDSN := filepath.Join(dir, "primary.db")
	replicaDSN := filepath.Join(dir, "replica.db")

	// 提前分别在主库和从库写入不同数据，用于验证读写路由是否生效。
	initDB := func(dsn, name string) {
		if _, err := OpenDatasource(DatasourceConfig{Driver: "sqlite", Source: dsn}, nil, nil); err == nil {
			t.Fatal("nil opener should fail")
		}
		m, err := NewManager(MultiDBConfig{Default: DatasourceConfig{Driver: "sqlite", Source: dsn}})
		if err != nil {
			t.Fatalf("init %s: %v", dsn, err)
		}
		defer func() { _ = m.Close(context.Background()) }()
		d := m.Default()
		if err := d.AutoMigrate(&mgrTestItem{}); err != nil {
			t.Fatal(err)
		}
		if err := d.Create(&mgrTestItem{ID: 1, Name: name}).Error; err != nil {
			t.Fatal(err)
		}
	}
	initDB(primaryDSN, "primary-row")
	initDB(replicaDSN, "replica-row")

	m, err := NewManager(MultiDBConfig{
		Default: DatasourceConfig{
			Driver:   "sqlite",
			Source:   primaryDSN,
			Replicas: []string{replicaDSN},
			Policy:   "round_robin",
		},
	})
	if err != nil {
		t.Fatalf("NewManager with replicas failed: %v", err)
	}
	t.Cleanup(func() { _ = m.Close(context.Background()) })

	db := m.Default()
	// 普通 SELECT 应路由到从库。
	var gotRead mgrTestItem
	if err := db.First(&gotRead, 1).Error; err != nil {
		t.Fatal(err)
	}
	if gotRead.Name != "replica-row" {
		t.Fatalf("expected SELECT routed to replica-row, got %q", gotRead.Name)
	}

	// 强制走主库应读到主库数据。
	var gotWrite mgrTestItem
	if err := db.Clauses(dbresolver.Write).First(&gotWrite, 1).Error; err != nil {
		t.Fatal(err)
	}
	if gotWrite.Name != "primary-row" {
		t.Fatalf("expected dbresolver.Write routed to primary-row, got %q", gotWrite.Name)
	}

	// 写操作应落入主库，事务内读也应看到主库数据。
	if err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&mgrTestItem{ID: 2, Name: "written-in-tx"}).Error; err != nil {
			return err
		}
		var inside mgrTestItem
		if err := tx.First(&inside, 2).Error; err != nil {
			return err
		}
		if inside.Name != "written-in-tx" {
			t.Fatalf("tx read mismatch: %+v", inside)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestManagerValidationAndUnknownDriver(t *testing.T) {
	if _, err := NewManager(MultiDBConfig{Default: DatasourceConfig{Driver: "oracle", Source: "dsn"}}); !errors.Is(err, ErrUnknownDriver) {
		t.Fatalf("expected ErrUnknownDriver, got %v", err)
	}
	if _, err := NewManager(MultiDBConfig{Default: DatasourceConfig{Driver: "sqlite", Source: ":memory:", Policy: "bogus"}}); !errors.Is(err, ErrInvalidDatasourceConfig) {
		t.Fatalf("expected ErrInvalidDatasourceConfig for bogus policy, got %v", err)
	}
	if _, err := NewManager(MultiDBConfig{
		Default: DatasourceConfig{Driver: "sqlite", Source: ":memory:"},
		Datasources: map[string]DatasourceConfig{
			"default": {Driver: "sqlite", Source: ":memory:"},
		},
	}); !errors.Is(err, ErrInvalidDatasourceConfig) {
		t.Fatalf("expected ErrInvalidDatasourceConfig for reserved name, got %v", err)
	}
}

func TestRedactDSN(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"user:s3cr3t@tcp(127.0.0.1:3306)/app?charset=utf8mb4", "user:***@tcp(127.0.0.1:3306)/app?charset=utf8mb4"},
		{"postgres://admin:topsecret@127.0.0.1:5432/app?sslmode=disable", "postgres://admin:***@127.0.0.1:5432/app?sslmode=disable"},
		{"host=127.0.0.1 user=admin password=mysecret dbname=app", "host=127.0.0.1 user=admin password=*** dbname=app"},
	}
	for _, tc := range cases {
		got := RedactDSN(tc.in)
		if got != tc.want {
			t.Errorf("RedactDSN(%q) = %q, want %q", tc.in, got, tc.want)
		}
		if strings.Contains(got, "s3cr3t") || strings.Contains(got, "topsecret") || strings.Contains(got, "mysecret") {
			t.Errorf("RedactDSN leaked secret: %q", got)
		}
	}
}

func TestDatasourceConfigUnmarshalSnakeAndCamel(t *testing.T) {
	var snake DatasourceConfig
	err := yaml.Unmarshal([]byte(`
driver: mysql
source: dsn-snake
auto_init: false
max_idle_conns: 10
max_open_conns: 50
conn_max_idle_time: 120
conn_max_lifetime: 1800
`), &snake)
	if err != nil {
		t.Fatalf("unmarshal snake_case failed: %v", err)
	}
	if snake.AutoInit == nil || *snake.AutoInit || snake.MaxIdleConns != 10 || snake.MaxOpenConns != 50 || snake.ConnMaxIdleTime != 120 || snake.ConnMaxLifeTime != 1800 {
		t.Fatalf("unexpected snake_case config: %+v", snake)
	}

	var camel DatasourceConfig
	err = yaml.Unmarshal([]byte(`
driver: postgres
source: dsn-camel
autoInit: true
maxIdleConns: 8
maxOpenConns: 40
connMaxIdleTime: 60
connMaxLifeTime: 900
`), &camel)
	if err != nil {
		t.Fatalf("unmarshal camelCase failed: %v", err)
	}
	if camel.AutoInit == nil || !*camel.AutoInit || camel.MaxIdleConns != 8 || camel.MaxOpenConns != 40 || camel.ConnMaxIdleTime != 60 || camel.ConnMaxLifeTime != 900 {
		t.Fatalf("unexpected camelCase config: %+v", camel)
	}
}
