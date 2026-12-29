package token

import (
	"context"
	"encoding/json"
	"net/netip"
	"time"
)

// RevokeReason 细分会话下线原因码，便于前端准确提示用户。
type RevokeReason string

const (
	// RevokeReplaced 被其他设备顶下线。
	RevokeReplaced RevokeReason = "REPLACED"
	// RevokeKicked 被管理员强退。
	RevokeKicked RevokeReason = "KICKED"
	// RevokeLogout 用户主动登出。
	RevokeLogout RevokeReason = "LOGOUT"
	// RevokePwdChanged 因修改/重置密码全端下线。
	RevokePwdChanged RevokeReason = "PWD_CHANGED"
	// RevokeClientDisabled 因客户端停用下线。
	RevokeClientDisabled RevokeReason = "CLIENT_DISABLED"
	// RevokeReuseDetected 检测到 Refresh Token 重放攻击。
	RevokeReuseDetected RevokeReason = "REUSE_DETECTED"
	// RevokeIdleExpired 空闲超时。
	RevokeIdleExpired RevokeReason = "IDLE_EXPIRED"
	// RevokeSessionGone 会话不存在或已自然过期。
	RevokeSessionGone RevokeReason = "SESSION_GONE"
)

// TokenPair 表示一次签发或轮换返回的双令牌对。
type TokenPair struct {
	AccessToken     string `json:"access_token"`
	RefreshToken    string `json:"refresh_token"`
	AccessExpireAt  int64  `json:"access_expire_at"`
	RefreshExpireAt int64  `json:"refresh_expire_at"`
	SessionID       string `json:"session_id"`
}

// TokenSession 是存储在 auth:{u:uid}:sess:{sid} 的唯一权威会话模型。
// ClientID 为一等字段，Refresh 轮换时深拷贝保留 Attributes 与 LoginAt。
type TokenSession struct {
	SessionID             string          `json:"session_id"`
	UserID                int64           `json:"user_id"`
	Username              string          `json:"username"`
	ClientID              string          `json:"client_id"`
	RoleID                int64           `json:"role_id"`
	RoleKey               string          `json:"role_key"`
	RoleName              string          `json:"role_name"`
	DeptID                int64           `json:"dept_id"`
	DeptName              string          `json:"dept_name"`
	DataScope             string          `json:"data_scope"`
	AccessJTI             string          `json:"access_jti"`
	PrevAccessJTI         string          `json:"prev_access_jti,omitempty"`
	PrevAccessGraceUntil  int64           `json:"prev_access_grace_until,omitempty"`
	RefreshJTI            string          `json:"refresh_jti"`
	PrevRefreshJTI        string          `json:"prev_refresh_jti,omitempty"`
	PrevRefreshGraceUntil int64           `json:"prev_refresh_grace_until,omitempty"`
	GraceTokenPair        *TokenPair      `json:"grace_token_pair,omitempty"`
	RefreshFamilyGen      int64           `json:"refresh_family_gen"`
	DeviceInfo            string          `json:"device_info"`
	LoginIP               string          `json:"login_ip"`
	LoginAt               int64           `json:"login_at"`
	LastActiveAt          int64           `json:"last_active_at"`
	IdleTimeoutSec        int64           `json:"idle_timeout_sec"`
	AccessExpireAt        int64           `json:"access_expire_at"`
	RefreshExpireAt       int64           `json:"refresh_expire_at"`
	UserInfo              json.RawMessage `json:"user_info,omitempty"`
	Attributes            map[string]any  `json:"attributes,omitempty"`
}

// SessionInfo 是面向在线用户管理列表的安全投影（不包含任何 JTI 或令牌）。
type SessionInfo struct {
	SessionID    string `json:"session_id"`
	UserID       int64  `json:"user_id"`
	Username     string `json:"username"`
	ClientID     string `json:"client_id"`
	DeviceInfo   string `json:"device_info"`
	LoginIP      string `json:"login_ip"`
	LoginAt      int64  `json:"login_at"`
	LastActiveAt int64  `json:"last_active_at"`
	Current      bool   `json:"current"`
}

// CreateTokenRequest 描述签发双令牌会话的输入参数。
type CreateTokenRequest struct {
	UserID      int64
	Username    string
	ClientID    string
	RoleID      int64
	RoleKey     string
	RoleName    string
	DeptID      int64
	DeptName    string
	DataScope   string
	DeviceInfo  string
	LoginIP     string
	IdleTimeout time.Duration
	AccessTTL   time.Duration
	RefreshTTL  time.Duration
	UserInfo    json.RawMessage
	Attributes  map[string]any
}

// ClientPolicy 描述客户端实时安全策略。
type ClientPolicy struct {
	ClientID     string
	Enabled      bool
	IdleTimeout  time.Duration
	AllowedPaths []string
	IPWhitelist  []netip.Prefix
	GrantTypes   map[string]bool // 精确集合匹配，严禁子串 contains
}

// AllowGrantType 执行精确集合匹配校验授权类型（严禁子串包含判定）。
func (p *ClientPolicy) AllowGrantType(grantType string) bool {
	if p == nil || !p.Enabled || len(p.GrantTypes) == 0 {
		return false
	}
	return p.GrantTypes[grantType]
}

// AllowIP 校验客户端来源 IP 是否命中白名单（空白名单表示不限制）。
func (p *ClientPolicy) AllowIP(clientIP string) bool {
	if p == nil || !p.Enabled {
		return false
	}
	if len(p.IPWhitelist) == 0 {
		return true
	}
	addr, err := netip.ParseAddr(clientIP)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	for _, pfx := range p.IPWhitelist {
		if pfx.Contains(addr) {
			return true
		}
	}
	return false
}

// AllowPath 校验请求路径是否在 AllowedPaths 内（空列表表示不限制）。
func (p *ClientPolicy) AllowPath(fullPath string) bool {
	if p == nil || !p.Enabled {
		return false
	}
	if len(p.AllowedPaths) == 0 {
		return true
	}
	for _, allowed := range p.AllowedPaths {
		if allowed == fullPath {
			return true
		}
	}
	return false
}

// ClientPolicyProvider 提供客户端实时策略（实现方应加 30~60s 短缓存并在变更时主动驱逐）。
type ClientPolicyProvider interface {
	GetClientPolicy(ctx context.Context, clientID string) (*ClientPolicy, error)
}

// Hooks 提供零强依赖的可观测性回调。
type Hooks struct {
	OnRevoked       func(userID int64, sessionID string, reason RevokeReason)
	OnReuseDetected func(userID int64, sessionID string)
}

// TokenManager 定义双令牌会话核心接口。
type TokenManager interface {
	CreateToken(ctx context.Context, req CreateTokenRequest) (*TokenPair, *TokenSession, error)
	Authenticate(ctx context.Context, accessToken string) (*TokenSession, string, error)
	Refresh(ctx context.Context, refreshToken string) (*TokenPair, *TokenSession, error)
	LogoutByAccess(ctx context.Context, accessToken string) error
	LogoutByRefresh(ctx context.Context, refreshToken string) error
	ListSessions(ctx context.Context, userID int64, currentSessionID string) ([]SessionInfo, error)
	KickSession(ctx context.Context, ownerUserID int64, sessionID string) error
	AdminKickSession(ctx context.Context, userID int64, sessionID string, reason RevokeReason) error
	KickAllSessions(ctx context.Context, userID int64, reason RevokeReason) error
	UpdateSession(ctx context.Context, userID int64, sessionID string, mutate func(*TokenSession)) error
}
