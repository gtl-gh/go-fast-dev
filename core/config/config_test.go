package config

import (
	"testing"

	"github.com/gtl-gh/go-fast-dev/core/config/source/memory"
)

func TestSetupSingleAndMultiDatasourcesAndExtend(t *testing.T) {
	type sampleExt struct {
		Enabled bool   `json:"enabled"`
		Name    string `json:"name"`
	}
	getExt := RegisterExtend[sampleExt]("test_core_cfg_ext")

	raw := []byte(`
settings:
  application:
    mode: prod
    port: 8088
  database:
    driver: sqlite
    source: ":memory:"
    replicas:
      - ":memory:"
    policy: round_robin
  datasources:
    analytics:
      driver: postgres
      source: postgres://u:p@127.0.0.1:5432/ana
  extend:
    test_core_cfg_ext:
      enabled: true
      name: fastdev
`)
	origApp := *ApplicationConfig
	origDB := *DatabaseConfig
	origDS := DatasourcesConfig
	t.Cleanup(func() {
		*ApplicationConfig = origApp
		*DatabaseConfig = origDB
		DatasourcesConfig = origDS
	})

	Setup(memory.NewSource(memory.WithYAML(raw)))

	if ApplicationConfig.Mode != "prod" || ApplicationConfig.Port != 8088 {
		t.Fatalf("unexpected ApplicationConfig: %+v", ApplicationConfig)
	}
	if DatabaseConfig.Driver != "sqlite" || len(DatabaseConfig.Replicas) != 1 || DatabaseConfig.Policy != "round_robin" {
		t.Fatalf("unexpected DatabaseConfig: %+v", DatabaseConfig)
	}
	if ds, ok := DatasourcesConfig["analytics"]; !ok || ds.Driver != "postgres" {
		t.Fatalf("unexpected DatasourcesConfig: %+v", DatasourcesConfig)
	}
	ext := getExt()
	if !ext.Enabled || ext.Name != "fastdev" {
		t.Fatalf("unexpected extend snapshot: %+v", ext)
	}
}

func TestSetupStorageRedisAndMemoryModes(t *testing.T) {
	origStorage := *StorageConfig
	origCache := *CacheConfig
	origQueue := *QueueConfig
	t.Cleanup(func() {
		*StorageConfig = origStorage
		*CacheConfig = origCache
		*QueueConfig = origQueue
	})

	redisYAML := []byte(`
settings:
  storage:
    driver: redis
    redis:
      addr: 10.0.0.1:6379
      password: pwd
      db: 2
      queue:
        group: grp-a
        key_prefix: pref-a
        max_attempts: 7
    memory:
      queue:
        pool_size: 2048
`)
	Setup(memory.NewSource(memory.WithYAML(redisYAML)))
	if StorageConfig.Driver != "redis" || StorageConfig.Redis == nil || StorageConfig.Redis.Addr != "10.0.0.1:6379" {
		t.Fatalf("unexpected StorageConfig: %+v", StorageConfig)
	}
	if CacheConfig.Redis == nil || CacheConfig.Redis.Addr != "10.0.0.1:6379" || CacheConfig.Redis.DB != 2 {
		t.Fatalf("unexpected CacheConfig.Redis: %+v", CacheConfig.Redis)
	}
	if QueueConfig.Redis == nil || QueueConfig.Redis.Addr != "10.0.0.1:6379" || QueueConfig.Redis.Group != "grp-a" || QueueConfig.Redis.KeyPrefix != "pref-a" || QueueConfig.Redis.MaxAttempts != 7 {
		t.Fatalf("unexpected QueueConfig.Redis: %+v", QueueConfig.Redis)
	}

	memYAML := []byte(`
settings:
  storage:
    driver: memory
    memory:
      queue:
        pool_size: 512
`)
	Setup(memory.NewSource(memory.WithYAML(memYAML)))
	if CacheConfig.Redis != nil || CacheConfig.Memory == nil {
		t.Fatalf("expected memory cache mode, got %+v", CacheConfig)
	}
	if QueueConfig.Redis != nil || QueueConfig.Memory == nil || QueueConfig.Memory.PoolSize != 512 {
		t.Fatalf("expected memory queue with pool_size 512, got %+v", QueueConfig)
	}
}

func TestSetupFlatSnakeCaseSettings(t *testing.T) {
	origApp := *ApplicationConfig
	origLogger := *LoggerConfig
	origJwt := *JwtConfig
	origDS := DatasourcesConfig
	origStorage := *StorageConfig
	origExtend := ExtendConfig
	t.Cleanup(func() {
		*ApplicationConfig = origApp
		*LoggerConfig = origLogger
		*JwtConfig = origJwt
		DatasourcesConfig = origDS
		*StorageConfig = origStorage
		ExtendConfig = origExtend
	})

	type fakeExtend struct {
		Cors struct {
			AllowOrigins     []string `json:"allowOrigins"`
			AllowCredentials bool     `json:"allowCredentials"`
		} `json:"cors"`
		Database struct {
			AutoInit *bool `json:"autoInit"`
		} `json:"database"`
		Shutdown struct {
			Drain   *int `json:"drain"`
			Server  *int `json:"server"`
			Cleanup *int `json:"cleanup"`
		} `json:"shutdown"`
		FastDev struct {
			Enabled bool `json:"enabled"`
			Token   struct {
				Secret string `json:"secret"`
			} `json:"token"`
			Captcha struct {
				RequireInDev bool `json:"require_in_dev"`
			} `json:"captcha"`
		} `json:"fastdev"`
	}
	var gotExt fakeExtend
	ExtendConfig = &gotExt

	raw := []byte(`
settings:
  server:
    mode: prod
    host: 127.0.0.1
    port: 9090
    name: demo-svc
    read_timeout: 45
    write_timeout: 60
    enable_data_scope: true
    cors:
      allow_origins: ["https://app.example.com"]
      allow_credentials: true
    shutdown:
      drain: 2
      server: 6
      cleanup: 4
  logger:
    level: info
    audit_log_db: true
  datasources:
    master:
      driver: mysql
      source: user:pass@tcp(127.0.0.1:3306)/app
      auto_init: false
      max_idle_conns: 15
      max_open_conns: 80
      conn_max_lifetime: 1800
  storage:
    driver: memory
    memory:
      queue:
        pool_size: 256
  auth:
    token:
      secret: "shared-secret-value-1234567890"
      timeout: 7200
    captcha:
      require_in_dev: true
  fastdev:
    enabled: true
`)
	Setup(memory.NewSource(memory.WithYAML(raw)))

	if ApplicationConfig.Mode != "prod" || ApplicationConfig.Port != 9090 || ApplicationConfig.ReadTimeout != 45 || ApplicationConfig.WriterTimeout != 60 || !ApplicationConfig.EnableDP {
		t.Fatalf("unexpected ApplicationConfig: %+v", ApplicationConfig)
	}
	if !LoggerConfig.EnabledDB {
		t.Fatalf("expected LoggerConfig.EnabledDB true from audit_log_db")
	}
	master := DatasourcesConfig["master"]
	if master.Driver != "mysql" || master.MaxOpenConns != 80 || master.MaxIdleConns != 15 || master.ConnMaxLifeTime != 1800 {
		t.Fatalf("unexpected master datasource: %+v", master)
	}
	if gotExt.Database.AutoInit == nil || *gotExt.Database.AutoInit {
		t.Fatalf("expected database.autoInit false, got %+v", gotExt.Database)
	}
	if JwtConfig.Secret != "shared-secret-value-1234567890" || JwtConfig.Timeout != 7200 {
		t.Fatalf("unexpected JwtConfig: %+v", JwtConfig)
	}
	if !gotExt.FastDev.Enabled || gotExt.FastDev.Token.Secret != "shared-secret-value-1234567890" || !gotExt.FastDev.Captcha.RequireInDev {
		t.Fatalf("unexpected fastdev sync: %+v", gotExt.FastDev)
	}
	if gotExt.Shutdown.Drain == nil || *gotExt.Shutdown.Drain != 2 || *gotExt.Shutdown.Server != 6 || *gotExt.Shutdown.Cleanup != 4 {
		t.Fatalf("unexpected shutdown sync: %+v", gotExt.Shutdown)
	}
	if len(gotExt.Cors.AllowOrigins) != 1 || gotExt.Cors.AllowOrigins[0] != "https://app.example.com" || !gotExt.Cors.AllowCredentials {
		t.Fatalf("unexpected cors sync: %+v", gotExt.Cors)
	}
}
