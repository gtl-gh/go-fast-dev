package dbx

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/glebarez/sqlite"
	"go.yaml.in/yaml/v3"
	"gorm.io/gorm"
	"gorm.io/plugin/dbresolver"
)

var (
	// ErrDatasourceNotFound 表示按名称查找的命名数据源不存在。
	ErrDatasourceNotFound = errors.New("dbx: datasource not found")
	// ErrUnknownDriver 表示未注册对应驱动名称的 Opener。
	ErrUnknownDriver = errors.New("dbx: unknown database driver")
	// ErrInvalidDatasourceConfig 表示数据源配置校验未通过。
	ErrInvalidDatasourceConfig = errors.New("dbx: invalid datasource config")
)

// Opener 将 DSN 转换为对应数据库的 gorm.Dialector。
type Opener func(dsn string) gorm.Dialector

// ResolverRule 描述单组读写分离或按表路由规则，对应一次 dbresolver.Register。
type ResolverRule struct {
	Sources  []string `yaml:"sources" json:"sources"`
	Replicas []string `yaml:"replicas" json:"replicas"`
	Policy   string   `yaml:"policy" json:"policy"`
	Tables   []string `yaml:"tables" json:"tables"`
}

// DatasourceConfig 描述单个数据源的连接、连接池及可选读写分离配置。
// 支持两种等价的读写分离写法：
//  1. 简化写法：直接在 Replicas（及可选 Sources/Policy/Tables）上声明；
//  2. 高级写法：通过 Registers 声明多组按表路由的主从规则。
type DatasourceConfig struct {
	Driver          string         `yaml:"driver" json:"driver"`
	Source          string         `yaml:"source" json:"source"`
	AutoInit        *bool          `yaml:"auto_init" json:"auto_init"`
	Sources         []string       `yaml:"sources" json:"sources"`
	Replicas        []string       `yaml:"replicas" json:"replicas"`
	Policy          string         `yaml:"policy" json:"policy"`
	Tables          []string       `yaml:"tables" json:"tables"`
	Registers       []ResolverRule `yaml:"registers" json:"registers"`
	MaxIdleConns    int            `yaml:"max_idle_conns" json:"max_idle_conns"`
	MaxOpenConns    int            `yaml:"max_open_conns" json:"max_open_conns"`
	ConnMaxIdleTime int            `yaml:"conn_max_idle_time" json:"conn_max_idle_time"`
	ConnMaxLifeTime int            `yaml:"conn_max_lifetime" json:"conn_max_lifetime"`
}

// UnmarshalYAML 解析 DatasourceConfig，优先使用 snake_case 键名并兼容旧版 camelCase 键名。
func (c *DatasourceConfig) UnmarshalYAML(value *yaml.Node) error {
	type rawDatasource struct {
		Driver            string         `yaml:"driver"`
		Source            string         `yaml:"source"`
		AutoInit          *bool          `yaml:"auto_init"`
		AutoInitCamel     *bool          `yaml:"autoInit"`
		Sources           []string       `yaml:"sources"`
		Replicas          []string       `yaml:"replicas"`
		Policy            string         `yaml:"policy"`
		Tables            []string       `yaml:"tables"`
		Registers         []ResolverRule `yaml:"registers"`
		MaxIdleConns      *int           `yaml:"max_idle_conns"`
		MaxIdleConnsCamel *int           `yaml:"maxIdleConns"`
		MaxOpenConns      *int           `yaml:"max_open_conns"`
		MaxOpenConnsCamel *int           `yaml:"maxOpenConns"`
		ConnMaxIdle       *int           `yaml:"conn_max_idle_time"`
		ConnMaxIdleCamel  *int           `yaml:"connMaxIdleTime"`
		ConnMaxLife       *int           `yaml:"conn_max_lifetime"`
		ConnMaxLifeCamel  *int           `yaml:"connMaxLifeTime"`
	}
	var raw rawDatasource
	if err := value.Decode(&raw); err != nil {
		return err
	}
	c.Driver = raw.Driver
	c.Source = raw.Source
	c.Sources = raw.Sources
	c.Replicas = raw.Replicas
	c.Policy = raw.Policy
	c.Tables = raw.Tables
	c.Registers = raw.Registers
	if raw.AutoInit != nil {
		c.AutoInit = raw.AutoInit
	} else {
		c.AutoInit = raw.AutoInitCamel
	}
	if raw.MaxIdleConns != nil {
		c.MaxIdleConns = *raw.MaxIdleConns
	} else if raw.MaxIdleConnsCamel != nil {
		c.MaxIdleConns = *raw.MaxIdleConnsCamel
	}
	if raw.MaxOpenConns != nil {
		c.MaxOpenConns = *raw.MaxOpenConns
	} else if raw.MaxOpenConnsCamel != nil {
		c.MaxOpenConns = *raw.MaxOpenConnsCamel
	}
	if raw.ConnMaxIdle != nil {
		c.ConnMaxIdleTime = *raw.ConnMaxIdle
	} else if raw.ConnMaxIdleCamel != nil {
		c.ConnMaxIdleTime = *raw.ConnMaxIdleCamel
	}
	if raw.ConnMaxLife != nil {
		c.ConnMaxLifeTime = *raw.ConnMaxLife
	} else if raw.ConnMaxLifeCamel != nil {
		c.ConnMaxLifeTime = *raw.ConnMaxLifeCamel
	}
	return nil
}

// SetDefaults 归一化驱动名称与默认策略字段。
func (c *DatasourceConfig) SetDefaults() {
	c.Driver = strings.ToLower(strings.TrimSpace(c.Driver))
	c.Source = strings.TrimSpace(c.Source)
	c.Policy = strings.ToLower(strings.TrimSpace(c.Policy))
	for i := range c.Registers {
		c.Registers[i].Policy = strings.ToLower(strings.TrimSpace(c.Registers[i].Policy))
	}
}

// Validate 校验单个数据源配置的完整性与合法性。
func (c *DatasourceConfig) Validate() error {
	if c == nil {
		return fmt.Errorf("%w: config is nil", ErrInvalidDatasourceConfig)
	}
	if strings.TrimSpace(c.Driver) == "" {
		return fmt.Errorf("%w: driver is required", ErrInvalidDatasourceConfig)
	}
	if strings.TrimSpace(c.Source) == "" {
		return fmt.Errorf("%w: source is required", ErrInvalidDatasourceConfig)
	}
	if c.MaxIdleConns < 0 || c.MaxOpenConns < 0 || c.ConnMaxIdleTime < 0 || c.ConnMaxLifeTime < 0 {
		return fmt.Errorf("%w: pool limits cannot be negative", ErrInvalidDatasourceConfig)
	}
	if err := validatePolicy(c.Policy); err != nil {
		return err
	}
	for i := range c.Registers {
		if err := validatePolicy(c.Registers[i].Policy); err != nil {
			return fmt.Errorf("register[%d]: %w", i, err)
		}
	}
	return nil
}

func validatePolicy(policy string) error {
	switch strings.ToLower(strings.TrimSpace(policy)) {
	case "", "random", "round_robin", "roundrobin":
		return nil
	default:
		return fmt.Errorf("%w: unsupported policy %q", ErrInvalidDatasourceConfig, policy)
	}
}

// MultiDBConfig 描述默认主库及可选命名异构多数据源集合。
type MultiDBConfig struct {
	Default     DatasourceConfig            `yaml:"default" json:"default"`
	Datasources map[string]DatasourceConfig `yaml:"datasources" json:"datasources"`
}

// SetDefaults 对默认库与全部命名数据源应用默认值归一化。
func (c *MultiDBConfig) SetDefaults() {
	c.Default.SetDefaults()
	for name, ds := range c.Datasources {
		ds.SetDefaults()
		c.Datasources[name] = ds
	}
}

// Validate 校验默认库及全部命名数据源配置。
func (c *MultiDBConfig) Validate() error {
	if err := c.Default.Validate(); err != nil {
		return fmt.Errorf("default: %w", err)
	}
	for name, ds := range c.Datasources {
		trimmed := strings.TrimSpace(name)
		if trimmed == "" || trimmed == "default" {
			return fmt.Errorf("%w: reserved or empty datasource name %q", ErrInvalidDatasourceConfig, name)
		}
		if err := ds.Validate(); err != nil {
			return fmt.Errorf("datasource %q: %w", name, err)
		}
	}
	return nil
}

type roundRobinPolicy struct {
	idx atomic.Uint64
}

func (p *roundRobinPolicy) Resolve(connPools []gorm.ConnPool) gorm.ConnPool {
	if len(connPools) == 0 {
		return nil
	}
	n := p.idx.Add(1) - 1
	return connPools[n%uint64(len(connPools))]
}

func resolvePolicy(name string) dbresolver.Policy {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "round_robin", "roundrobin":
		return &roundRobinPolicy{}
	default:
		return dbresolver.RandomPolicy{}
	}
}

type poolTracker struct {
	mu    sync.Mutex
	pools []*sql.DB
}

func (pt *poolTracker) add(pool gorm.ConnPool) {
	if sdb, ok := pool.(*sql.DB); ok && sdb != nil {
		pt.mu.Lock()
		pt.pools = append(pt.pools, sdb)
		pt.mu.Unlock()
	}
}

func (pt *poolTracker) closeAll() error {
	pt.mu.Lock()
	pools := pt.pools
	pt.pools = nil
	pt.mu.Unlock()
	var errs []error
	seen := make(map[*sql.DB]struct{}, len(pools))
	for _, p := range pools {
		if _, dup := seen[p]; dup {
			continue
		}
		seen[p] = struct{}{}
		if err := p.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

type trackingDialector struct {
	gorm.Dialector
	tracker *poolTracker
}

func (d trackingDialector) Initialize(db *gorm.DB) error {
	err := d.Dialector.Initialize(db)
	if err == nil && d.tracker != nil {
		d.tracker.add(db.ConnPool)
	}
	return err
}

// OpenDatasource 打开单个数据源并按需挂载读写分离/按表路由规则及连接池参数。
func OpenDatasource(cfg DatasourceConfig, opener Opener, gormCfg *gorm.Config) (*gorm.DB, error) {
	db, tracker, err := openDatasourceTracked(cfg, opener, gormCfg)
	if err != nil {
		return nil, err
	}
	_ = tracker
	return db, nil
}

func openDatasourceTracked(cfg DatasourceConfig, opener Opener, gormCfg *gorm.Config) (*gorm.DB, *poolTracker, error) {
	cfg.SetDefaults()
	if err := cfg.Validate(); err != nil {
		return nil, nil, err
	}
	if opener == nil {
		return nil, nil, fmt.Errorf("%w: %s", ErrUnknownDriver, cfg.Driver)
	}
	if gormCfg == nil {
		gormCfg = &gorm.Config{}
	}

	tracker := &poolTracker{}
	db, err := gorm.Open(trackingDialector{Dialector: opener(cfg.Source), tracker: tracker}, gormCfg)
	if err != nil {
		return nil, nil, fmt.Errorf("dbx: open %s failed: %w", cfg.Driver, err)
	}

	// 将简化字段 Replicas/Sources/Policy/Tables 与高级字段 Registers 合并处理。
	rules := make([]ResolverRule, 0, len(cfg.Registers)+1)
	if len(cfg.Sources) > 0 || len(cfg.Replicas) > 0 || len(cfg.Tables) > 0 {
		rules = append(rules, ResolverRule{
			Sources:  cfg.Sources,
			Replicas: cfg.Replicas,
			Policy:   cfg.Policy,
			Tables:   cfg.Tables,
		})
	}
	rules = append(rules, cfg.Registers...)

	var resolver *dbresolver.DBResolver
	for _, r := range rules {
		if len(r.Sources) == 0 && len(r.Replicas) == 0 && len(r.Tables) == 0 {
			continue
		}
		rc := dbresolver.Config{
			Policy: resolvePolicy(r.Policy),
		}
		if len(r.Sources) > 0 {
			rc.Sources = make([]gorm.Dialector, len(r.Sources))
			for i, dsn := range r.Sources {
				rc.Sources[i] = trackingDialector{Dialector: opener(dsn), tracker: tracker}
			}
		}
		if len(r.Replicas) > 0 {
			rc.Replicas = make([]gorm.Dialector, len(r.Replicas))
			for i, dsn := range r.Replicas {
				rc.Replicas[i] = trackingDialector{Dialector: opener(dsn), tracker: tracker}
			}
		}
		tables := make([]any, len(r.Tables))
		for i, tbl := range r.Tables {
			tables[i] = tbl
		}
		if resolver == nil {
			resolver = dbresolver.Register(rc, tables...)
		} else {
			resolver = resolver.Register(rc, tables...)
		}
	}

	if resolver != nil {
		if cfg.MaxIdleConns > 0 {
			resolver = resolver.SetMaxIdleConns(cfg.MaxIdleConns)
		}
		if cfg.MaxOpenConns > 0 {
			resolver = resolver.SetMaxOpenConns(cfg.MaxOpenConns)
		}
		if cfg.ConnMaxIdleTime > 0 {
			resolver = resolver.SetConnMaxIdleTime(time.Duration(cfg.ConnMaxIdleTime) * time.Second)
		}
		if cfg.ConnMaxLifeTime > 0 {
			resolver = resolver.SetConnMaxLifetime(time.Duration(cfg.ConnMaxLifeTime) * time.Second)
		}
		if err := db.Use(resolver); err != nil {
			_ = tracker.closeAll()
			return nil, nil, fmt.Errorf("dbx: register dbresolver failed: %w", err)
		}
	}

	if sqlDB, err := db.DB(); err == nil && sqlDB != nil {
		tracker.add(sqlDB)
		if cfg.MaxIdleConns > 0 {
			sqlDB.SetMaxIdleConns(cfg.MaxIdleConns)
		}
		if cfg.MaxOpenConns > 0 {
			sqlDB.SetMaxOpenConns(cfg.MaxOpenConns)
		}
		if cfg.ConnMaxIdleTime > 0 {
			sqlDB.SetConnMaxIdleTime(time.Duration(cfg.ConnMaxIdleTime) * time.Second)
		}
		if cfg.ConnMaxLifeTime > 0 {
			sqlDB.SetConnMaxLifetime(time.Duration(cfg.ConnMaxLifeTime) * time.Second)
		}
	}

	return db, tracker, nil
}

// ManagerOption 配置 Manager 构建行为。
type ManagerOption func(*managerOptions)

type managerOptions struct {
	openers map[string]Opener
	gormCfg *gorm.Config
	logger  *slog.Logger
}

// WithOpener 注册指定数据库驱动的 Opener（如 "mysql"、"postgres"）。
func WithOpener(driver string, fn Opener) ManagerOption {
	return func(o *managerOptions) {
		if fn == nil {
			return
		}
		if o.openers == nil {
			o.openers = make(map[string]Opener)
		}
		o.openers[strings.ToLower(strings.TrimSpace(driver))] = fn
	}
}

// WithGormConfig 指定创建各数据源时共用的 gorm.Config。
func WithGormConfig(cfg *gorm.Config) ManagerOption {
	return func(o *managerOptions) {
		o.gormCfg = cfg
	}
}

// WithLogger 指定初始化与关闭日志使用的 *slog.Logger。
func WithLogger(l *slog.Logger) ManagerOption {
	return func(o *managerOptions) {
		o.logger = l
	}
}

// Manager 管理默认主库与命名异构多数据源实例。
// 并发安全：构建完成后所有读方法仅读取受保护的不可变映射，Close 幂等执行。
type Manager struct {
	mu        sync.RWMutex
	defaultDB *gorm.DB
	dbs       map[string]*gorm.DB
	trackers  map[string]*poolTracker
	closed    bool
	logger    *slog.Logger
}

// NewManager 根据 MultiDBConfig 初始化默认库及全部命名异构数据源。
// 默认内置纯 Go "sqlite" Opener，其他驱动通过 WithOpener 注入。
// 任意数据源初始化失败时会自动关闭此前已打开的所有连接，避免资源泄漏。
func NewManager(cfg MultiDBConfig, opts ...ManagerOption) (*Manager, error) {
	cfg.SetDefaults()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	opt := managerOptions{
		openers: map[string]Opener{
			"sqlite": sqlite.Open,
		},
		gormCfg: &gorm.Config{},
		logger:  slog.Default(),
	}
	for _, fn := range opts {
		if fn != nil {
			fn(&opt)
		}
	}

	m := &Manager{
		dbs:      make(map[string]*gorm.DB, len(cfg.Datasources)+1),
		trackers: make(map[string]*poolTracker, len(cfg.Datasources)+1),
		logger:   opt.logger,
	}

	openNamed := func(name string, ds DatasourceConfig) (*gorm.DB, *poolTracker, error) {
		opener, ok := opt.openers[ds.Driver]
		if !ok {
			return nil, nil, fmt.Errorf("%w: %s (datasource %q)", ErrUnknownDriver, ds.Driver, name)
		}
		db, tracker, err := openDatasourceTracked(ds, opener, opt.gormCfg)
		if err != nil {
			return nil, nil, fmt.Errorf("datasource %q: %w", name, err)
		}
		if opt.logger != nil {
			opt.logger.Info("dbx datasource connected", "name", name, "driver", ds.Driver, "dsn", RedactDSN(ds.Source))
		}
		return db, tracker, nil
	}

	defaultDB, defaultTracker, err := openNamed("default", cfg.Default)
	if err != nil {
		return nil, err
	}
	m.defaultDB = defaultDB
	m.dbs["default"] = defaultDB
	m.trackers["default"] = defaultTracker

	names := make([]string, 0, len(cfg.Datasources))
	for name := range cfg.Datasources {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		db, tracker, err := openNamed(name, cfg.Datasources[name])
		if err != nil {
			_ = m.Close(context.Background())
			return nil, err
		}
		m.dbs[name] = db
		m.trackers[name] = tracker
	}
	return m, nil
}

// Default 返回默认主库实例（若 Manager 已关闭则返回 nil）。
func (m *Manager) Default() *gorm.DB {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.closed {
		return nil
	}
	return m.defaultDB
}

// Get 按名称获取数据源；name 为 "" 或 "default" 时返回默认主库，未找到返回 ErrDatasourceNotFound。
func (m *Manager) Get(name string) (*gorm.DB, error) {
	if m == nil {
		return nil, ErrDatasourceNotFound
	}
	key := strings.TrimSpace(name)
	if key == "" {
		key = "default"
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.closed {
		return nil, ErrDatasourceNotFound
	}
	db, ok := m.dbs[key]
	if !ok || db == nil {
		return nil, fmt.Errorf("%w: %q", ErrDatasourceNotFound, name)
	}
	return db, nil
}

// WithContext 返回绑定指定 context 的数据源句柄。
func (m *Manager) WithContext(ctx context.Context, name string) (*gorm.DB, error) {
	db, err := m.Get(name)
	if err != nil {
		return nil, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return db.WithContext(ctx), nil
}

// Names 返回全部已注册数据源名称（按字典序排列，含 "default"）。
func (m *Manager) Names() []string {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	names := make([]string, 0, len(m.dbs))
	for k := range m.dbs {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}

// Ping 并发检测所有数据源连通性，返回存在错误的数据源映射；全正常时返回空 map。
func (m *Manager) Ping(ctx context.Context) map[string]error {
	if m == nil {
		return map[string]error{"default": ErrDatasourceNotFound}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	m.mu.RLock()
	snapshot := make(map[string]*gorm.DB, len(m.dbs))
	for k, v := range m.dbs {
		snapshot[k] = v
	}
	m.mu.RUnlock()

	errs := make(map[string]error)
	var mu sync.Mutex
	var wg sync.WaitGroup
	for name, db := range snapshot {
		wg.Add(1)
		go func(n string, d *gorm.DB) {
			defer wg.Done()
			sqlDB, err := d.DB()
			if err == nil {
				err = sqlDB.PingContext(ctx)
			}
			if err != nil {
				mu.Lock()
				errs[n] = err
				mu.Unlock()
			}
		}(name, db)
	}
	wg.Wait()
	return errs
}

// Close 幂等关闭所有已注册数据源的底层连接池。
func (m *Manager) Close(ctx context.Context) error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	snapshotDBs := m.dbs
	snapshotTrackers := m.trackers
	m.dbs = nil
	m.trackers = nil
	m.defaultDB = nil
	m.mu.Unlock()

	if ctx == nil {
		ctx = context.Background()
	}
	done := make(chan error, 1)
	go func() {
		var joined []error
		for name, tracker := range snapshotTrackers {
			if tracker != nil {
				if err := tracker.closeAll(); err != nil {
					joined = append(joined, fmt.Errorf("datasource %q: %w", name, err))
				}
			}
		}
		for name, db := range snapshotDBs {
			if _, tracked := snapshotTrackers[name]; tracked {
				continue
			}
			if err := closeSQLDB(db); err != nil {
				joined = append(joined, fmt.Errorf("datasource %q: %w", name, err))
			}
		}
		done <- errors.Join(joined...)
	}()

	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func closeSQLDB(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	sqlDB, err := db.DB()
	if err != nil || sqlDB == nil {
		return err
	}
	return sqlDB.Close()
}

var (
	urlPassRe   = regexp.MustCompile(`(://[^:@/?#\s]+):([^@/?#\s]*)@`)
	mysqlPassRe = regexp.MustCompile(`^([^:@/]+):([^@]*)@`)
	kvPassRe    = regexp.MustCompile(`(?i)\b(password|pwd)=([^\s;]+)`)
)

// RedactDSN 脱敏 DSN 中的密码信息，避免凭证落盘到日志。
func RedactDSN(dsn string) string {
	s := strings.TrimSpace(dsn)
	if s == "" {
		return ""
	}
	if strings.Contains(s, "://") && urlPassRe.MatchString(s) {
		return urlPassRe.ReplaceAllString(s, "$1:***@")
	}
	if mysqlPassRe.MatchString(s) {
		return mysqlPassRe.ReplaceAllString(s, "$1:***@")
	}
	return kvPassRe.ReplaceAllString(s, "$1=***")
}
