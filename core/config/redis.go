package config

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"os"
	"sync"
	"time"

	goredis "github.com/redis/go-redis/v9"
)

// RedisOptions 描述 Redis 连接参数；优先使用 URL，否则使用 Addr 等独立字段。
type RedisOptions struct {
	URL        string `yaml:"url" json:"url"`
	Network    string `yaml:"network" json:"network"`
	Addr       string `yaml:"addr" json:"addr"`
	Username   string `yaml:"username" json:"username"`
	Password   string `yaml:"password" json:"password"`
	DB         int    `yaml:"db" json:"db"`
	PoolSize   int    `yaml:"pool_size" json:"pool_size"`
	MaxRetries int    `yaml:"max_retries" json:"max_retries"`
	Tls        *Tls   `yaml:"tls" json:"tls"`
}

// Tls 指定 Redis TLS 证书路径。
type Tls struct {
	Cert string `yaml:"cert" json:"cert"`
	Key  string `yaml:"key" json:"key"`
	Ca   string `yaml:"ca" json:"ca"`
}

// GetRedisOptions 将配置转换为 go-redis Options。
func (e RedisOptions) GetRedisOptions() (*goredis.Options, error) {
	if e.URL != "" {
		return goredis.ParseURL(e.URL)
	}
	if e.Addr == "" {
		return nil, errors.New("config: redis needs either url or addr")
	}
	o := &goredis.Options{
		Network:    e.Network,
		Addr:       e.Addr,
		Username:   e.Username,
		Password:   e.Password,
		DB:         e.DB,
		PoolSize:   e.PoolSize,
		MaxRetries: e.MaxRetries,
	}
	var err error
	o.TLSConfig, err = e.Tls.config()
	if err != nil {
		return nil, err
	}
	return o, nil
}

const redisSetupTimeout = 5 * time.Second

type redisClientKey struct {
	network, addr, username, password string
	db                                int
	tls                               bool
	certFile, keyFile, caFile         string
}

var redisClients struct {
	sync.Mutex
	byKey map[redisClientKey]*goredis.Client
}

// Client 连接并验证 Redis 可用性；相同目标地址/凭据共享同一个连接池。
func (e RedisOptions) Client(ctx context.Context) (*goredis.Client, error) {
	o, err := e.GetRedisOptions()
	if err != nil {
		return nil, err
	}
	k := redisClientKey{
		network:  o.Network,
		addr:     o.Addr,
		username: o.Username,
		password: o.Password,
		db:       o.DB,
		tls:      o.TLSConfig != nil,
	}
	if e.URL == "" && e.Tls != nil {
		k.certFile, k.keyFile, k.caFile = e.Tls.Cert, e.Tls.Key, e.Tls.Ca
	}

	redisClients.Lock()
	defer redisClients.Unlock()
	if c, ok := redisClients.byKey[k]; ok {
		return c, nil
	}
	client := goredis.NewClient(o)
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), redisSetupTimeout)
		defer cancel()
	}
	if err := client.Ping(ctx).Err(); err != nil {
		_ = client.Close()
		return nil, err
	}
	if redisClients.byKey == nil {
		redisClients.byKey = make(map[redisClientKey]*goredis.Client)
	}
	redisClients.byKey[k] = client
	return client, nil
}

func (e RedisOptions) connect() (*goredis.Client, error) {
	ctx, cancel := context.WithTimeout(context.Background(), redisSetupTimeout)
	defer cancel()
	return e.Client(ctx)
}

func (e *Tls) config() (*tls.Config, error) {
	if e == nil {
		return nil, nil
	}
	cert, err := tls.LoadX509KeyPair(e.Cert, e.Key)
	if err != nil {
		return nil, err
	}
	c := &tls.Config{Certificates: []tls.Certificate{cert}}
	if e.Ca == "" {
		return c, nil
	}
	ca, err := os.ReadFile(e.Ca)
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(ca) {
		return nil, errors.New("config: no certificate found in " + e.Ca)
	}
	c.RootCAs = pool
	return c, nil
}
