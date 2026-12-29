package token

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	goredis "github.com/redis/go-redis/v9"

	"github.com/gtl-gh/go-fast-dev/dbx"
	"github.com/gtl-gh/go-fast-dev/errx"
)

// 同槽 Redis Key 模板（统一 {u:uid} Hash Tag，100% 兼容 Redis Cluster）。
func sessKey(uid int64, sid string) string {
	return fmt.Sprintf("auth:{u:%d}:sess:%s", uid, sid)
}

func zsetKey(uid int64) string {
	return fmt.Sprintf("auth:{u:%d}:zset", uid)
}

func revKey(uid int64, sid string) string {
	return fmt.Sprintf("auth:{u:%d}:rev:%s", uid, sid)
}

// Manager 实现基于 3-Key 同槽 Redis Lua 的双令牌会话管理。
// 并发安全：Manager 可作为单例在多协程请求间安全复用。
type Manager struct {
	client goredis.UniversalClient
	codec  *JWTCodec
	cfg    Config
	policy ClientPolicyProvider
	clock  func() time.Time
	logger *slog.Logger
	hooks  Hooks
}

// Option 自定义 Manager 可选依赖。
type Option func(*Manager)

// WithClientPolicyProvider 注入客户端实时策略提供器。
func WithClientPolicyProvider(p ClientPolicyProvider) Option {
	return func(m *Manager) { m.policy = p }
}

// WithClock 注入可控时钟（主要用于测试）。
func WithClock(clock func() time.Time) Option {
	return func(m *Manager) {
		if clock != nil {
			m.clock = clock
		}
	}
}

// WithLogger 注入可选标准库日志器。
func WithLogger(l *slog.Logger) Option {
	return func(m *Manager) {
		if l != nil {
			m.logger = l
		}
	}
}

// WithHooks 注入零强依赖可观测回调。
func WithHooks(h Hooks) Option {
	return func(m *Manager) { m.hooks = h }
}

// NewManager 创建并校验双令牌管理器。
func NewManager(client goredis.UniversalClient, cfg Config, opts ...Option) (*Manager, error) {
	if client == nil {
		return nil, errors.New("token: nil redis client")
	}
	cfg.SetDefaults()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	m := &Manager{
		client: client,
		cfg:    cfg,
		clock:  time.Now,
		logger: slog.Default(),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(m)
		}
	}
	codec, err := NewJWTCodec(cfg, m.clock)
	if err != nil {
		return nil, err
	}
	m.codec = codec
	return m, nil
}

// CreateToken 签发全新双令牌会话并按 maxDevices 驱逐最老设备（写 REPLACED 原因码）。
func (m *Manager) CreateToken(ctx context.Context, req CreateTokenRequest) (*TokenPair, *TokenSession, error) {
	if req.UserID <= 0 {
		return nil, nil, errx.ErrBadRequest.WithMessage("无效用户 ID")
	}
	now := m.clock()
	nowMs := now.UnixMilli()

	accessTTL := req.AccessTTL
	if accessTTL <= 0 {
		accessTTL = m.cfg.AccessTTL
	}
	refreshTTL := req.RefreshTTL
	if refreshTTL <= 0 {
		refreshTTL = m.cfg.RefreshTTL
	}
	if refreshTTL <= accessTTL {
		return nil, nil, errors.New("token: refreshTTL must exceed accessTTL")
	}

	sid := dbx.NewUUIDv7()
	accessJTI := dbx.NewUUIDv7()
	refreshJTI := dbx.NewUUIDv7()
	accessExp := now.Add(accessTTL)
	refreshExp := now.Add(refreshTTL)

	accessTok, err := m.codec.SignAccess(req.UserID, sid, req.ClientID, accessJTI, accessExp)
	if err != nil {
		return nil, nil, err
	}
	refreshTok, err := m.codec.SignRefresh(req.UserID, sid, req.ClientID, refreshJTI, refreshExp)
	if err != nil {
		return nil, nil, err
	}

	sess := &TokenSession{
		SessionID:       sid,
		UserID:          req.UserID,
		Username:        req.Username,
		ClientID:        req.ClientID,
		RoleID:          req.RoleID,
		RoleKey:         req.RoleKey,
		RoleName:        req.RoleName,
		DeptID:          req.DeptID,
		DeptName:        req.DeptName,
		DataScope:       req.DataScope,
		AccessJTI:       accessJTI,
		RefreshJTI:      refreshJTI,
		DeviceInfo:      req.DeviceInfo,
		LoginIP:         req.LoginIP,
		LoginAt:         nowMs,
		LastActiveAt:    nowMs,
		IdleTimeoutSec:  int64(req.IdleTimeout.Seconds()),
		AccessExpireAt:  accessExp.UnixMilli(),
		RefreshExpireAt: refreshExp.UnixMilli(),
		UserInfo:        req.UserInfo,
		Attributes:      cloneMap(req.Attributes),
	}
	raw, err := json.Marshal(sess)
	if err != nil {
		return nil, nil, err
	}

	// 原子写入会话、只延长不缩短 ZSET TTL 并在同槽 Lua 内弹出超限最老设备，消除高并发登录 TOCTOU。
	evictedRaw, err := createSessionScript.Run(ctx, m.client,
		[]string{sessKey(req.UserID, sid), zsetKey(req.UserID)},
		string(raw), sid, nowMs, refreshTTL.Milliseconds(), m.cfg.MaxDevices,
	).Slice()
	if err != nil {
		return nil, nil, err
	}
	for _, item := range evictedRaw {
		if oldSID, ok := item.(string); ok && oldSID != "" {
			if kErr := m.AdminKickSession(ctx, req.UserID, oldSID, RevokeReplaced); kErr != nil {
				m.logger.Warn("evict old session failed", "user_id", req.UserID, "sid", oldSID, "err", kErr)
			}
		}
	}

	pair := &TokenPair{
		AccessToken:     accessTok,
		RefreshToken:    refreshTok,
		AccessExpireAt:  sess.AccessExpireAt,
		RefreshExpireAt: sess.RefreshExpireAt,
		SessionID:       sid,
	}
	return pair, sess, nil
}

// Authenticate 执行 1 RTT 会话鉴权（GET 单 Key 并在内存校验 JTI/宽限/空闲超时），
// 若命中自动续期窗口则在同槽 Lua 原子签发新 Access Token。
func (m *Manager) Authenticate(ctx context.Context, accessToken string) (*TokenSession, string, error) {
	claims, err := m.codec.ParseAccess(accessToken)
	if err != nil {
		return nil, "", errx.ErrUnauthorized.WithCode(errx.CodeTokenExpired).WithCause(err)
	}

	// 热路径：普通认证严格仅 1 次 Redis GET RTT。
	raw, err := m.client.Get(ctx, sessKey(claims.UserID, claims.SessionID)).Bytes()
	if err != nil {
		if errors.Is(err, goredis.Nil) {
			return nil, "", m.revokedError(ctx, claims.UserID, claims.SessionID)
		}
		return nil, "", errx.ErrUnauthorized.WithCause(err)
	}

	var sess TokenSession
	if err := json.Unmarshal(raw, &sess); err != nil {
		return nil, "", errx.ErrUnauthorized.WithCause(err)
	}

	now := m.clock()
	nowMs := now.UnixMilli()
	if sess.RefreshExpireAt <= nowMs {
		return nil, "", errx.ErrUnauthorized.WithCode(errx.CodeTokenExpired)
	}

	// 校验 AccessJTI 或静默续期宽限期内的 PrevAccessJTI。
	if sess.AccessJTI != claims.ID {
		inGrace := sess.PrevAccessJTI != "" && sess.PrevAccessJTI == claims.ID && nowMs <= sess.PrevAccessGraceUntil
		if !inGrace {
			return nil, "", errx.ErrUnauthorized.WithCode(errx.CodeTokenExpired)
		}
	}

	// 空闲超时检查。
	if sess.IdleTimeoutSec > 0 {
		idleLimitMs := sess.IdleTimeoutSec * 1000
		if nowMs-sess.LastActiveAt > idleLimitMs {
			_ = m.AdminKickSession(ctx, sess.UserID, sess.SessionID, RevokeIdleExpired)
			return nil, "", errx.ErrUnauthorized.WithCode(errx.CodeTokenExpired).WithMessage("登录已超时，请重新登录")
		}
	}

	// 自动静默续期窗口（仅当前主 AccessJTI 触发，避免宽限旧请求重复续期）。
	newAccessToken := ""
	if sess.AccessJTI == claims.ID && m.cfg.AutoRefresh > 0 && time.Duration(sess.AccessExpireAt-nowMs)*time.Millisecond <= m.cfg.AutoRefresh {
		newJTI := dbx.NewUUIDv7()
		newExp := now.Add(m.cfg.AccessTTL)
		if newExp.UnixMilli() > sess.RefreshExpireAt {
			newExp = time.UnixMilli(sess.RefreshExpireAt)
		}
		signed, err := m.codec.SignAccess(sess.UserID, sess.SessionID, sess.ClientID, newJTI, newExp)
		if err == nil {
			ok, luaErr := renewAccessScript.Run(ctx, m.client,
				[]string{sessKey(sess.UserID, sess.SessionID)},
				sess.AccessJTI, newJTI, newExp.UnixMilli(), m.cfg.AccessGrace.Milliseconds(), nowMs,
			).Int64()
			if luaErr == nil && ok == 1 {
				newAccessToken = signed
				sess.PrevAccessJTI = sess.AccessJTI
				sess.PrevAccessGraceUntil = nowMs + m.cfg.AccessGrace.Milliseconds()
				sess.AccessJTI = newJTI
				sess.AccessExpireAt = newExp.UnixMilli()
				sess.LastActiveAt = nowMs
			}
		}
	} else if sess.IdleTimeoutSec > 0 && nowMs-sess.LastActiveAt >= m.cfg.IdleTouchEvery.Milliseconds() {
		// 节流回写 LastActiveAt，避免普通 GET 产生额外写入 RTT。
		_, _ = touchSessionScript.Run(ctx, m.client, []string{sessKey(sess.UserID, sess.SessionID)}, nowMs).Result()
	}

	return &sess, newAccessToken, nil
}

// Refresh 原子轮换双令牌并执行防复活重放检测。
// 并发刷新命中短宽限期时幂等返回同对新令牌；宽限期外重放精确吊销当前 sessionID 并写入 REUSE_DETECTED。
func (m *Manager) Refresh(ctx context.Context, refreshToken string) (*TokenPair, *TokenSession, error) {
	claims, err := m.codec.ParseRefresh(refreshToken)
	if err != nil {
		return nil, nil, errx.ErrUnauthorized.WithCode(errx.CodeTokenExpired).WithCause(err)
	}

	now := m.clock()
	nowMs := now.UnixMilli()
	newAccessJTI := dbx.NewUUIDv7()
	newRefreshJTI := dbx.NewUUIDv7()
	newAccessExp := now.Add(m.cfg.AccessTTL)
	newRefreshExp := claims.ExpiresAt.Time

	accessTok, err := m.codec.SignAccess(claims.UserID, claims.SessionID, claims.ClientID, newAccessJTI, newAccessExp)
	if err != nil {
		return nil, nil, err
	}
	refreshTok, err := m.codec.SignRefresh(claims.UserID, claims.SessionID, claims.ClientID, newRefreshJTI, newRefreshExp)
	if err != nil {
		return nil, nil, err
	}

	pair := TokenPair{
		AccessToken:     accessTok,
		RefreshToken:    refreshTok,
		AccessExpireAt:  newAccessExp.UnixMilli(),
		RefreshExpireAt: newRefreshExp.UnixMilli(),
		SessionID:       claims.SessionID,
	}
	pairJSON, err := json.Marshal(pair)
	if err != nil {
		return nil, nil, err
	}

	res, err := refreshRotateScript.Run(ctx, m.client,
		[]string{sessKey(claims.UserID, claims.SessionID), zsetKey(claims.UserID), revKey(claims.UserID, claims.SessionID)},
		claims.SessionID,
		claims.ID,
		nowMs,
		newAccessJTI,
		newRefreshJTI,
		newAccessExp.UnixMilli(),
		m.cfg.AccessGrace.Milliseconds(),
		m.cfg.RefreshGrace.Milliseconds(),
		string(pairJSON),
		m.cfg.AccessTTL.Milliseconds(),
		string(RevokeReuseDetected),
	).Slice()
	if err != nil {
		return nil, nil, errx.ErrUnauthorized.WithCause(err)
	}
	if len(res) < 2 {
		return nil, nil, errx.ErrUnauthorized
	}

	status, _ := res[0].(int64)
	payload, _ := res[1].(string)
	switch status {
	case 1:
		sess, _ := m.loadSession(ctx, claims.UserID, claims.SessionID)
		return &pair, sess, nil
	case 2:
		var gracePair TokenPair
		if err := json.Unmarshal([]byte(payload), &gracePair); err != nil {
			return nil, nil, errx.ErrUnauthorized.WithCause(err)
		}
		sess, _ := m.loadSession(ctx, claims.UserID, claims.SessionID)
		return &gracePair, sess, nil
	default:
		reason := RevokeReason(payload)
		if reason == RevokeReuseDetected {
			if m.hooks.OnReuseDetected != nil {
				m.hooks.OnReuseDetected(claims.UserID, claims.SessionID)
			}
			if m.hooks.OnRevoked != nil {
				m.hooks.OnRevoked(claims.UserID, claims.SessionID, RevokeReuseDetected)
			}
		}
		return nil, nil, reasonToError(reason)
	}
}

// LogoutByAccess 支持传入已过期的 Access Token（只要在 Refresh 窗口内）定位并吊销整个会话。
func (m *Manager) LogoutByAccess(ctx context.Context, accessToken string) error {
	claims, err := m.codec.ParseAccessAllowExpired(accessToken)
	if err != nil {
		return errx.ErrUnauthorized.WithCause(err)
	}
	return m.AdminKickSession(ctx, claims.UserID, claims.SessionID, RevokeLogout)
}

// LogoutByRefresh 根据 Refresh Token 吊销对应会话。
func (m *Manager) LogoutByRefresh(ctx context.Context, refreshToken string) error {
	claims, err := m.codec.ParseRefresh(refreshToken)
	if err != nil {
		return errx.ErrUnauthorized.WithCause(err)
	}
	return m.AdminKickSession(ctx, claims.UserID, claims.SessionID, RevokeLogout)
}

// ListSessions 返回用户当前所有活跃会话的安全投影（自动剔除过期脏成员）。
func (m *Manager) ListSessions(ctx context.Context, userID int64, currentSessionID string) ([]SessionInfo, error) {
	sids, err := m.client.ZRevRange(ctx, zsetKey(userID), 0, -1).Result()
	if err != nil {
		return nil, err
	}
	out := make([]SessionInfo, 0, len(sids))
	for _, sid := range sids {
		sess, err := m.loadSession(ctx, userID, sid)
		if err != nil || sess == nil {
			_ = m.client.ZRem(ctx, zsetKey(userID), sid).Err()
			continue
		}
		out = append(out, SessionInfo{
			SessionID:    sess.SessionID,
			UserID:       sess.UserID,
			Username:     sess.Username,
			ClientID:     sess.ClientID,
			DeviceInfo:   sess.DeviceInfo,
			LoginIP:      sess.LoginIP,
			LoginAt:      sess.LoginAt,
			LastActiveAt: sess.LastActiveAt,
			Current:      sess.SessionID == currentSessionID,
		})
	}
	return out, nil
}

// KickSession 严格在 Redis Lua 内校验 session.UserID == ownerUserID 后删会话，阻断跨用户 IDOR。
// 由于 Key 带 {u:ownerUserID} Hash Tag，若会话不存在于当前用户槽位则返回 ErrForbidden。
func (m *Manager) KickSession(ctx context.Context, ownerUserID int64, sessionID string) error {
	if ownerUserID <= 0 || sessionID == "" {
		return errx.ErrBadRequest
	}
	code, err := kickSessionScript.Run(ctx, m.client,
		[]string{sessKey(ownerUserID, sessionID), zsetKey(ownerUserID), revKey(ownerUserID, sessionID)},
		sessionID,
		strconv.FormatInt(ownerUserID, 10),
		"1",
		string(RevokeKicked),
		m.cfg.AccessTTL.Milliseconds(),
	).Int64()
	if err != nil {
		return err
	}
	if code == -1 || code == 0 {
		return errx.ErrForbidden.WithMessage("无权下线他人会话")
	}
	if code == 1 && m.hooks.OnRevoked != nil {
		m.hooks.OnRevoked(ownerUserID, sessionID, RevokeKicked)
	}
	return nil
}

// AdminKickSession 由管理员或系统策略强退指定会话并写入真实原因码。
func (m *Manager) AdminKickSession(ctx context.Context, userID int64, sessionID string, reason RevokeReason) error {
	if userID <= 0 || sessionID == "" {
		return errx.ErrBadRequest
	}
	if reason == "" {
		reason = RevokeKicked
	}
	code, err := kickSessionScript.Run(ctx, m.client,
		[]string{sessKey(userID, sessionID), zsetKey(userID), revKey(userID, sessionID)},
		sessionID,
		strconv.FormatInt(userID, 10),
		"0",
		string(reason),
		m.cfg.AccessTTL.Milliseconds(),
	).Int64()
	if err != nil {
		return err
	}
	if code == 1 && m.hooks.OnRevoked != nil {
		m.hooks.OnRevoked(userID, sessionID, reason)
	}
	return nil
}

// KickAllSessions 强退指定用户全部活跃会话（如改密、重置密码、禁用账号时调用）。
func (m *Manager) KickAllSessions(ctx context.Context, userID int64, reason RevokeReason) error {
	sids, err := m.client.ZRange(ctx, zsetKey(userID), 0, -1).Result()
	if err != nil {
		return err
	}
	for _, sid := range sids {
		if err := m.AdminKickSession(ctx, userID, sid, reason); err != nil {
			m.logger.Warn("kick session failed", "user_id", userID, "sid", sid, "err", err)
		}
	}
	return nil
}

// UpdateSession 更新会话载荷并严格保留剩余 RefreshExpireAt TTL，避免无限续命。
func (m *Manager) UpdateSession(ctx context.Context, userID int64, sessionID string, mutate func(*TokenSession)) error {
	if mutate == nil {
		return nil
	}
	sess, err := m.loadSession(ctx, userID, sessionID)
	if err != nil {
		return err
	}
	if sess == nil {
		return errx.ErrUnauthorized
	}
	mutate(sess)
	remain := time.Duration(sess.RefreshExpireAt-m.clock().UnixMilli()) * time.Millisecond
	if remain <= 0 {
		return errx.ErrUnauthorized
	}
	raw, err := json.Marshal(sess)
	if err != nil {
		return err
	}
	return m.client.Set(ctx, sessKey(userID, sessionID), raw, remain).Err()
}

func (m *Manager) loadSession(ctx context.Context, userID int64, sid string) (*TokenSession, error) {
	raw, err := m.client.Get(ctx, sessKey(userID, sid)).Bytes()
	if err != nil {
		if errors.Is(err, goredis.Nil) {
			return nil, nil
		}
		return nil, err
	}
	var sess TokenSession
	if err := json.Unmarshal(raw, &sess); err != nil {
		return nil, err
	}
	return &sess, nil
}

func (m *Manager) revokedError(ctx context.Context, uid int64, sid string) error {
	reason, err := m.client.Get(ctx, revKey(uid, sid)).Result()
	if err == nil && reason != "" {
		return reasonToError(RevokeReason(reason))
	}
	return reasonToError(RevokeSessionGone)
}

func reasonToError(r RevokeReason) error {
	switch r {
	case RevokeReplaced:
		return errx.ErrUnauthorized.WithCode(errx.CodeTokenReplaced).WithMessage("账号已在其他设备登录")
	case RevokeKicked:
		return errx.ErrUnauthorized.WithCode(errx.CodeTokenKicked).WithMessage("当前会话已被强制下线")
	case RevokePwdChanged:
		return errx.ErrUnauthorized.WithCode(errx.CodeTokenPwdChanged).WithMessage("密码已变更，请重新登录")
	case RevokeClientDisabled:
		return errx.ErrUnauthorized.WithCode(errx.CodeTokenClientDisabled).WithMessage("当前客户端已停用")
	case RevokeReuseDetected:
		return errx.ErrUnauthorized.WithCode(errx.CodeTokenReuseDetected).WithMessage("检测到异常令牌重用，请重新登录")
	case RevokeIdleExpired:
		return errx.ErrUnauthorized.WithCode(errx.CodeTokenExpired).WithMessage("会话长时间未操作已过期")
	default:
		return errx.ErrUnauthorized.WithCode(errx.CodeTokenExpired).WithMessage("登录已过期，请重新登录")
	}
}

func cloneMap(src map[string]any) map[string]any {
	if len(src) == 0 {
		return nil
	}
	cp := make(map[string]any, len(src))
	for k, v := range src {
		cp[k] = v
	}
	return cp
}
