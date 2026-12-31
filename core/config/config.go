// Package config 提供 YAML/JSON 配置加载、全局默认配置对象、无锁原子扩展配置热读取，
// 以及单主库 + 读写分离 + 异构多数据源配置结构。
package config

import (
	"encoding/json"
	"fmt"
	"log"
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

// Config 定义 settings 节点下的全部配置段。
type Config struct {
	Application *Application                    `yaml:"application" json:"application"`
	Ssl         *Ssl                            `yaml:"ssl" json:"ssl"`
	Logger      *Logger                         `yaml:"logger" json:"logger"`
	Jwt         *Jwt                            `yaml:"jwt" json:"jwt"`
	Database    *Database                       `yaml:"database" json:"database"`
	Datasources map[string]dbx.DatasourceConfig `yaml:"datasources" json:"datasources"`
	// Databases 仅用于检测并显式拒绝已移除的遗留多租户配置。
	Databases map[string]*Database `yaml:"databases" json:"databases"`
	Gen       *Gen                 `yaml:"gen" json:"gen"`
	Cache     *Cache               `yaml:"cache" json:"cache"`
	Queue     *Queue               `yaml:"queue" json:"queue"`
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
	if root.Settings.Datasources != nil {
		DatasourcesConfig = root.Settings.Datasources
	}
	if root.Settings.Databases != nil {
		DatabasesConfig = root.Settings.Databases
	}
	if root.Settings.Extend != nil {
		if err := applyExtendRaw(root.Settings.Extend); err != nil {
			return err
		}
	}
	return nil
}
