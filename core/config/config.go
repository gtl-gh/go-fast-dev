// Package config 提供 YAML/JSON 配置加载、全局默认配置对象、无锁原子扩展配置热读取，
// 以及单主库 + 读写分离 + 异构多数据源配置结构。
package config

import (
	"encoding/json"
	"fmt"
	"log"
	"maps"
	"os"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/gtl-gh/go-fast-dev/core/config/source"
	"github.com/gtl-gh/go-fast-dev/core/logger"
	"github.com/gtl-gh/go-fast-dev/core/storage"
	"github.com/gtl-gh/go-fast-dev/core/storage/cache"
	"github.com/gtl-gh/go-fast-dev/core/storage/queue"
	"github.com/gtl-gh/go-fast-dev/dbx"
)

// Application 定义应用基础配置。
type Application struct {
	ReadTimeout   int    `yaml:"readtimeout" json:"readtimeout"`
	WriterTimeout int    `yaml:"writertimeout" json:"writertimeout"`
	Host          string `yaml:"host" json:"host"`
	Port          int64  `yaml:"port" json:"port"`
	Name          string `yaml:"name" json:"name"`
	Mode          string `yaml:"mode" json:"mode"`
	DemoMsg       string `yaml:"demomsg" json:"demomsg"`
	EnableDP      bool   `yaml:"enabledp" json:"enabledp"`
}

// Ssl 定义 TLS 证书配置。
type Ssl struct {
	KeyStr string `yaml:"key" json:"key"`
	Pem    string `yaml:"pem" json:"pem"`
	Enable bool   `yaml:"enable" json:"enable"`
	Domain string `yaml:"domain" json:"domain"`
}

// ServerConfig 定义扁平化的服务与 HTTP 治理配置（映射 settings.server）。
type ServerConfig struct {
	Mode            string           `yaml:"mode" json:"mode"`
	Host            string           `yaml:"host" json:"host"`
	Port            int64            `yaml:"port" json:"port"`
	Name            string           `yaml:"name" json:"name"`
	ReadTimeout     int              `yaml:"read_timeout" json:"read_timeout"`
	WriteTimeout    int              `yaml:"write_timeout" json:"write_timeout"`
	EnableDataScope bool             `yaml:"enable_data_scope" json:"enable_data_scope"`
	Cors            *ServerCors      `yaml:"cors" json:"cors"`
	RateLimit       *ServerRateLimit `yaml:"rate_limit" json:"rate_limit"`
	Shutdown        *ServerShutdown  `yaml:"shutdown" json:"shutdown"`
	Frontend        *ServerFrontend  `yaml:"frontend" json:"frontend"`
}

// ServerCors 定义跨域响应头配置。
type ServerCors struct {
	AllowOrigins     []string `yaml:"allow_origins" json:"allow_origins"`
	AllowHeaders     []string `yaml:"allow_headers" json:"allow_headers"`
	AllowCredentials bool     `yaml:"allow_credentials" json:"allow_credentials"`
}

// ServerRateLimit 定义全局入站限流配置。
type ServerRateLimit struct {
	InboundQPS *float64 `yaml:"inbound_qps" json:"inbound_qps"`
}

// ServerShutdown 定义优雅停机三段超时预算与宽限期（单位：秒）。
type ServerShutdown struct {
	Drain   *int `yaml:"drain" json:"drain"`
	Server  *int `yaml:"server" json:"server"`
	Cleanup *int `yaml:"cleanup" json:"cleanup"`
	Grace   *int `yaml:"grace" json:"grace"`
}

// ServerFrontend 定义可选的一体化前端静态产物托管配置。
type ServerFrontend struct {
	Enabled      bool   `yaml:"enabled" json:"enabled"`
	PCDir        string `yaml:"pc_dir" json:"pc_dir"`
	MobileDir    string `yaml:"mobile_dir" json:"mobile_dir"`
	MobilePrefix string `yaml:"mobile_prefix" json:"mobile_prefix"`
}

// AuthConfig 定义统一认证配置（映射 settings.auth）。
type AuthConfig struct {
	Token   map[string]any `yaml:"token" json:"token"`
	Captcha map[string]any `yaml:"captcha" json:"captcha"`
}

// Logger 定义日志配置。
type Logger struct {
	Type         string `yaml:"type" json:"type"`
	Adapter      string `yaml:"adapter" json:"adapter"`
	Path         string `yaml:"path" json:"path"`
	Level        string `yaml:"level" json:"level"`
	Stdout       string `yaml:"stdout" json:"stdout"`
	Encoder      string `yaml:"encoder" json:"encoder"`
	EnableCaller bool   `yaml:"enableCaller" json:"enableCaller"`
	EnabledDB    bool   `yaml:"enableddb" json:"enableddb"`
	AuditLogDB   *bool  `yaml:"audit_log_db" json:"audit_log_db"`
	Cap          uint   `yaml:"cap" json:"cap"`
}

// Setup 将 Logger 配置应用到全局 logger.DefaultLogger。
func (e Logger) Setup() {
	opts := []logger.Option{}
	if lvl, err := logger.GetLevel(e.Level); err == nil {
		opts = append(opts, logger.WithLevel(lvl))
	}
	if e.Stdout == "" || e.Stdout == "default" || e.Stdout == "console" {
		opts = append(opts, logger.WithOutput(os.Stdout))
	}
	_ = logger.Init(opts...)
}

// Jwt 定义 JWT 认证配置。
type Jwt struct {
	Secret     string `yaml:"secret" json:"secret"`
	Timeout    int64  `yaml:"timeout" json:"timeout"`
	MaxRefresh int64  `yaml:"maxRefresh" json:"maxRefresh"`
}

// Database 直接复用 dbx.DatasourceConfig，支持单库、简化 Replicas 读写分离与 Registers 按表路由。
type Database struct {
	dbx.DatasourceConfig `yaml:",inline" json:",inline"`
}

// Gen 定义代码生成配置。
type Gen struct {
	DBName    string `yaml:"dbname" json:"dbname"`
	FrontPath string `yaml:"frontpath" json:"frontpath"`
}

// Cache 定义缓存后端配置；留空时默认使用进程内内存缓存。
type Cache struct {
	Redis  *RedisOptions `yaml:"redis" json:"redis"`
	Memory any           `yaml:"memory" json:"memory"`
}

// Setup 构建缓存适配器（优先 Redis，未配置时使用内存缓存）。
func (e Cache) Setup() (storage.AdapterCache, error) {
	if e.Redis == nil {
		return cache.NewMemory(), nil
	}
	client, err := e.Redis.connect()
	if err != nil {
		return nil, err
	}
	return cache.NewRedis(client), nil
}

// Queue 定义队列后端配置。
type Queue struct {
	Redis  *RedisQueue  `yaml:"redis" json:"redis"`
	Memory *QueueMemory `yaml:"memory" json:"memory"`
}

// QueueMemory 定义内存队列参数。
type QueueMemory struct {
	PoolSize uint `yaml:"poolSize" json:"poolSize"`
}

// RedisQueue 定义 Redis Stream 队列参数。
type RedisQueue struct {
	RedisOptions        `yaml:",inline" json:",inline"`
	Group               string `yaml:"group" json:"group"`
	KeyPrefix           string `yaml:"key_prefix" json:"key_prefix"`
	MaxAttempts         int    `yaml:"max_attempts" json:"max_attempts"`
	ClaimMinIdleSeconds int    `yaml:"claim_min_idle_seconds" json:"claim_min_idle_seconds"`
}

// Empty 判断是否未配置任何队列后端。
func (e Queue) Empty() bool {
	return e.Memory == nil && e.Redis == nil
}

// Setup 构建队列适配器（优先 Redis，否则使用内存队列）。
func (e Queue) Setup() (storage.AdapterQueue, error) {
	if e.Redis != nil {
		client, err := e.Redis.connect()
		if err != nil {
			return nil, err
		}
		return queue.NewRedis(client, e.Redis.Group, e.Redis.KeyPrefix), nil
	}
	var size uint
	if e.Memory != nil {
		size = e.Memory.PoolSize
	}
	return queue.NewMemory(size), nil
}

// Settings 是根配置结构。
type Settings struct {
	Settings Config `yaml:"settings" json:"settings"`
}

// Storage 定义统一的存储与消息后端配置（cache、queue 与上层组件共享同一份后端连接）。
// 切换 Driver（"redis" | "memory"）即可一键在分布式 Redis 与单机内存模式间切换。
type Storage struct {
	Driver string         `yaml:"driver" json:"driver"`
	Redis  *StorageRedis  `yaml:"redis" json:"redis"`
	Memory *StorageMemory `yaml:"memory" json:"memory"`
}

// StorageRedis 定义 Redis 后端连接及队列专属参数。
type StorageRedis struct {
	RedisOptions `yaml:",inline" json:",inline"`
	Queue        *StorageRedisQueue `yaml:"queue" json:"queue"`
}

// StorageRedisQueue 定义 Redis Stream 队列参数。
type StorageRedisQueue struct {
	Group               string `yaml:"group" json:"group"`
	KeyPrefix           string `yaml:"key_prefix" json:"key_prefix"`
	MaxAttempts         int    `yaml:"max_attempts" json:"max_attempts"`
	ClaimMinIdleSeconds int    `yaml:"claim_min_idle_seconds" json:"claim_min_idle_seconds"`
}

// StorageMemory 定义单机内存后端参数。
type StorageMemory struct {
	Queue *StorageMemoryQueue `yaml:"queue" json:"queue"`
}

// StorageMemoryQueue 定义内存队列参数。
type StorageMemoryQueue struct {
	PoolSize uint `yaml:"pool_size" json:"pool_size"`
}

// ApplyTo 将统一 Storage 配置派生同步至 CacheConfig 与 QueueConfig。
// 当 s 为空或未声明任何字段时直接返回，保持对旧版 settings.cache/settings.queue 配置的兼容。
func (s *Storage) ApplyTo(cacheCfg *Cache, queueCfg *Queue) {
	if s == nil || cacheCfg == nil || queueCfg == nil {
		return
	}
	if strings.TrimSpace(s.Driver) == "" && s.Redis == nil && s.Memory == nil {
		return
	}
	driver := strings.ToLower(strings.TrimSpace(s.Driver))
	if driver == "" {
		if s.Redis != nil && (strings.TrimSpace(s.Redis.Addr) != "" || strings.TrimSpace(s.Redis.URL) != "") {
			driver = "redis"
		} else {
			driver = "memory"
		}
	}
	switch driver {
	case "redis":
		if s.Redis == nil {
			return
		}
		ro := s.Redis.RedisOptions
		cacheCfg.Redis = &ro
		cacheCfg.Memory = nil
		rq := &RedisQueue{RedisOptions: ro}
		if s.Redis.Queue != nil {
			rq.Group = s.Redis.Queue.Group
			rq.KeyPrefix = s.Redis.Queue.KeyPrefix
			rq.MaxAttempts = s.Redis.Queue.MaxAttempts
			rq.ClaimMinIdleSeconds = s.Redis.Queue.ClaimMinIdleSeconds
		}
		queueCfg.Redis = rq
		queueCfg.Memory = nil
	case "memory":
		cacheCfg.Redis = nil
		cacheCfg.Memory = struct{}{}
		var poolSize uint = 1000
		if s.Memory != nil && s.Memory.Queue != nil && s.Memory.Queue.PoolSize > 0 {
			poolSize = s.Memory.Queue.PoolSize
		}
		queueCfg.Redis = nil
		queueCfg.Memory = &QueueMemory{PoolSize: poolSize}
	}
}

// Config 定义 settings 节点下的全部配置段。
type Config struct {
	Server      *ServerConfig                   `yaml:"server" json:"server"`
	Application *Application                    `yaml:"application" json:"application"`
	Ssl         *Ssl                            `yaml:"ssl" json:"ssl"`
	Logger      *Logger                         `yaml:"logger" json:"logger"`
	Jwt         *Jwt                            `yaml:"jwt" json:"jwt"`
	Auth        *AuthConfig                     `yaml:"auth" json:"auth"`
	Database    *Database                       `yaml:"database" json:"database"`
	Datasources map[string]dbx.DatasourceConfig `yaml:"datasources" json:"datasources"`
	// Databases 仅用于检测并显式拒绝已移除的遗留多租户配置。
	Databases map[string]*Database `yaml:"databases" json:"databases"`
	Gen       *Gen                 `yaml:"gen" json:"gen"`
	Storage   *Storage             `yaml:"storage" json:"storage"`
	Cache     *Cache               `yaml:"cache" json:"cache"`
	Queue     *Queue               `yaml:"queue" json:"queue"`
	FastDev   map[string]any       `yaml:"fastdev" json:"fastdev"`
	Extend    map[string]any       `yaml:"extend" json:"extend"`
}

// 全局默认配置指针。
var (
	ExtendConfig      any
	ApplicationConfig = new(Application)
	SslConfig         = new(Ssl)
	LoggerConfig      = new(Logger)
	JwtConfig         = new(Jwt)
	DatabaseConfig    = new(Database)
	DatasourcesConfig = map[string]dbx.DatasourceConfig{}
	DatabasesConfig   = map[string]*Database{}
	GenConfig         = new(Gen)
	StorageConfig     = new(Storage)
	CacheConfig       = new(Cache)
	QueueConfig       = new(Queue)
)

// Setup 从给定配置源加载配置，填充全局配置变量并依次执行回调。
func Setup(s source.Source, fs ...func()) {
	cs, err := s.Read()
	if err != nil {
		log.Fatalf("New config object fail: %s", err.Error())
	}
	if err := applyChangeSet(cs); err != nil {
		log.Fatalf("Decode config fail: %s", err.Error())
	}
	LoggerConfig.Setup()
	for _, fn := range fs {
		if fn != nil {
			fn()
		}
	}
	log.Println("config init")
}

func applyChangeSet(cs *source.ChangeSet) error {
	if cs == nil || len(cs.Data) == 0 {
		return nil
	}
	var freshStorage Storage
	var root Settings
	root.Settings = Config{
		Application: ApplicationConfig,
		Ssl:         SslConfig,
		Logger:      LoggerConfig,
		Jwt:         JwtConfig,
		Database:    DatabaseConfig,
		Datasources: DatasourcesConfig,
		Databases:   DatabasesConfig,
		Gen:         GenConfig,
		Storage:     &freshStorage,
		Cache:       CacheConfig,
		Queue:       QueueConfig,
	}

	switch strings.ToLower(strings.TrimSpace(cs.Format)) {
	case "json":
		if err := json.Unmarshal(cs.Data, &root); err != nil {
			return err
		}
	default:
		if err := yaml.Unmarshal(cs.Data, &root); err != nil {
			return fmt.Errorf("yaml unmarshal: %w", err)
		}
	}
	if LoggerConfig.AuditLogDB != nil {
		LoggerConfig.EnabledDB = *LoggerConfig.AuditLogDB
	}
	if root.Settings.Datasources != nil {
		DatasourcesConfig = root.Settings.Datasources
	}
	if root.Settings.Databases != nil {
		DatabasesConfig = root.Settings.Databases
	}
	if strings.TrimSpace(freshStorage.Driver) != "" || freshStorage.Redis != nil || freshStorage.Memory != nil {
		*StorageConfig = freshStorage
		StorageConfig.ApplyTo(CacheConfig, QueueConfig)
	}

	extendMap := make(map[string]any)
	maps.Copy(extendMap, root.Settings.Extend)

	if srv := root.Settings.Server; srv != nil {
		if srv.Mode != "" {
			ApplicationConfig.Mode = srv.Mode
		}
		if srv.Host != "" {
			ApplicationConfig.Host = srv.Host
		}
		if srv.Port != 0 {
			ApplicationConfig.Port = srv.Port
		}
		if srv.Name != "" {
			ApplicationConfig.Name = srv.Name
		}
		if srv.ReadTimeout != 0 {
			ApplicationConfig.ReadTimeout = srv.ReadTimeout
		}
		if srv.WriteTimeout != 0 {
			ApplicationConfig.WriterTimeout = srv.WriteTimeout
		}
		ApplicationConfig.EnableDP = srv.EnableDataScope
		if srv.Cors != nil {
			extendMap["cors"] = map[string]any{
				"allowOrigins":     srv.Cors.AllowOrigins,
				"allowHeaders":     srv.Cors.AllowHeaders,
				"allowCredentials": srv.Cors.AllowCredentials,
			}
		}
		if srv.RateLimit != nil {
			rl := map[string]any{}
			if srv.RateLimit.InboundQPS != nil {
				rl["inboundQPS"] = *srv.RateLimit.InboundQPS
			}
			extendMap["rateLimit"] = rl
		}
		if srv.Shutdown != nil {
			sh := map[string]any{}
			if srv.Shutdown.Drain != nil {
				sh["drain"] = *srv.Shutdown.Drain
			}
			if srv.Shutdown.Server != nil {
				sh["server"] = *srv.Shutdown.Server
			}
			if srv.Shutdown.Cleanup != nil {
				sh["cleanup"] = *srv.Shutdown.Cleanup
			}
			if srv.Shutdown.Grace != nil {
				sh["grace"] = *srv.Shutdown.Grace
			}
			extendMap["shutdown"] = sh
		}
		if srv.Frontend != nil {
			extendMap["frontend"] = map[string]any{
				"enabled":      srv.Frontend.Enabled,
				"pcDir":        srv.Frontend.PCDir,
				"mobileDir":    srv.Frontend.MobileDir,
				"mobilePrefix": srv.Frontend.MobilePrefix,
			}
		}
	}

	if master, ok := DatasourcesConfig["master"]; ok && master.AutoInit != nil {
		if _, hasLegacy := extendMap["database"]; !hasLegacy {
			extendMap["database"] = map[string]any{"autoInit": *master.AutoInit}
		}
	}

	fastdevMap := make(map[string]any)
	if existing, ok := extendMap["fastdev"].(map[string]any); ok {
		maps.Copy(fastdevMap, existing)
	}
	maps.Copy(fastdevMap, root.Settings.FastDev)

	if auth := root.Settings.Auth; auth != nil {
		if auth.Token != nil {
			if s, ok := auth.Token["secret"].(string); ok {
				JwtConfig.Secret = s
			}
			if t, ok := toInt64(auth.Token["timeout"]); ok {
				JwtConfig.Timeout = t
			}
			if mr, ok := toInt64(auth.Token["max_refresh"]); ok {
				JwtConfig.MaxRefresh = mr
			}
			fastdevMap["token"] = auth.Token
		}
		if auth.Captcha != nil {
			fastdevMap["captcha"] = auth.Captcha
		}
	}
	if len(fastdevMap) > 0 {
		extendMap["fastdev"] = fastdevMap
	}

	if len(extendMap) > 0 {
		if err := applyExtendRaw(extendMap); err != nil {
			return err
		}
	}
	return nil
}

func toInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case int:
		return int64(n), true
	case int64:
		return n, true
	case uint64:
		return int64(n), true
	case float64:
		return int64(n), true
	default:
		return 0, false
	}
}
