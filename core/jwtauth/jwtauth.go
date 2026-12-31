// Package jwtauth 提供基于 golang-jwt/jwt/v5 的 JWT 中间件与 token.TokenSession 上下文桥接工具。
package jwtauth

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"

	"github.com/gtl-gh/go-fast-dev/token"
)

// JWT Claims 与 gin.Context 约定的键名常量。
const (
	JwtPayloadKey      = "JWT_PAYLOAD"
	RawTokenContextKey = "JWT_TOKEN"
	IdentityKey        = "identity"
	NiceKey            = "nice"
	RoleIdKey          = "roleid"
	RoleKey            = "rolekey"
	RoleNameKey        = "rolename"
	DataScopeKey       = "datascope"
	DeptId             = "deptId"
	DeptIdLower        = "deptid"
	DeptName           = "deptName"
	DeptKey            = "deptkey"
)

var (
	// ErrMissingSecretKey 表示未配置 JWT 签名密钥。
	ErrMissingSecretKey = errors.New("secret key is required")
	// ErrForbidden 表示无权限访问。
	ErrForbidden = errors.New("you don't have permission to access this resource")
	// ErrMissingLoginValues 表示登录请求缺少必要字段。
	ErrMissingLoginValues = errors.New("missing Username or Password")
	// ErrFailedAuthentication 表示用户名或密码校验失败。
	ErrFailedAuthentication = errors.New("incorrect Username or Password")
	// ErrInvalidVerificationode 表示验证码校验失败。
	ErrInvalidVerificationode = errors.New("invalid verification code")
	// ErrExpiredToken 表示 Token 已过期。
	ErrExpiredToken = errors.New("token is expired")
	// ErrEmptyAuthHeader 表示缺少认证 Token。
	ErrEmptyAuthHeader = errors.New("auth header is empty")
	// ErrInvalidAuthHeader 表示认证头格式非法。
	ErrInvalidAuthHeader = errors.New("auth header is invalid")
)

// MapClaims 封装 JWT 载荷并提供安全数值提取方法。
type MapClaims map[string]any

// Int64 安全提取整数型 claim（兼容 int/int64/float64/json.Number/uint）。
func (c MapClaims) Int64(key string) (int64, bool) {
	v, ok := c[key]
	if !ok || v == nil {
		return 0, false
	}
	switch n := v.(type) {
	case int:
		return int64(n), true
	case int32:
		return int64(n), true
	case int64:
		return n, true
	case uint:
		return int64(n), true
	case uint32:
		return int64(n), true
	case uint64:
		return int64(n), true
	case float64:
		return int64(n), true
	case float32:
		return int64(n), true
	case json.Number:
		i, err := n.Int64()
		return i, err == nil
	case string:
		i, err := strconv.ParseInt(strings.TrimSpace(n), 10, 64)
		return i, err == nil
	default:
		return 0, false
	}
}

// GinJWTMiddleware 提供兼容传统单令牌模式与 Refresh/Logout 的 Gin JWT 中间件。
type GinJWTMiddleware struct {
	Realm           string
	Key             []byte
	Timeout         time.Duration
	MaxRefresh      time.Duration
	PayloadFunc     func(data any) MapClaims
	IdentityHandler func(c *gin.Context) any
	Authenticator   func(c *gin.Context) (any, error)
	Authorizator    func(data any, c *gin.Context) bool
	Unauthorized    func(c *gin.Context, code int, message string)
	TokenLookup     string
	TokenHeadName   string
	TimeFunc        func() time.Time
	SendCookie      bool
	SecureCookie    bool
	CookieHTTPOnly  bool
	CookieName      string
	CookieDomain    string
}

// New 初始化并校验 GinJWTMiddleware。
func New(m *GinJWTMiddleware) (*GinJWTMiddleware, error) {
	if m == nil {
		return nil, ErrMissingSecretKey
	}
	if len(m.Key) == 0 {
		return nil, ErrMissingSecretKey
	}
	if m.Realm == "" {
		m.Realm = "go-fast-dev"
	}
	if m.Timeout == 0 {
		m.Timeout = time.Hour
	}
	if m.TimeFunc == nil {
		m.TimeFunc = time.Now
	}
	if m.TokenLookup == "" {
		m.TokenLookup = "header: Authorization"
	}
	if m.TokenHeadName == "" {
		m.TokenHeadName = "Bearer"
	}
	if m.CookieName == "" {
		m.CookieName = "jwt"
	}
	if m.Unauthorized == nil {
		m.Unauthorized = func(c *gin.Context, code int, message string) {
			c.JSON(code, gin.H{"code": code, "msg": message})
		}
	}
	if m.Authorizator == nil {
		m.Authorizator = func(_ any, _ *gin.Context) bool { return true }
	}
	if m.IdentityHandler == nil {
		m.IdentityHandler = func(c *gin.Context) any {
			return ExtractClaims(c)[IdentityKey]
		}
	}
	return m, nil
}

// MiddlewareFunc 返回 Gin JWT 鉴权中间件。
func (mw *GinJWTMiddleware) MiddlewareFunc() gin.HandlerFunc {
	return func(c *gin.Context) {
		raw, err := mw.extractToken(c)
		if err != nil {
			mw.unauthorized(c, http.StatusUnauthorized, err.Error())
			return
		}
		claims, err := mw.parseToken(raw)
		if err != nil {
			mw.unauthorized(c, http.StatusUnauthorized, err.Error())
			return
		}
		c.Set(JwtPayloadKey, claims)
		c.Set(RawTokenContextKey, raw)
		id := mw.IdentityHandler(c)
		c.Set(IdentityKey, id)
		if !mw.Authorizator(id, c) {
			mw.unauthorized(c, http.StatusForbidden, ErrForbidden.Error())
			return
		}
		c.Next()
	}
}

// LoginHandler 处理登录请求并签发 JWT。
func (mw *GinJWTMiddleware) LoginHandler(c *gin.Context) {
	if mw.Authenticator == nil {
		mw.unauthorized(c, http.StatusInternalServerError, "authenticator not configured")
		return
	}
	data, err := mw.Authenticator(c)
	if err != nil {
		mw.unauthorized(c, http.StatusUnauthorized, err.Error())
		return
	}
	now := mw.TimeFunc()
	expire := now.Add(mw.Timeout)
	claims := jwt.MapClaims{}
	if mw.PayloadFunc != nil {
		for k, v := range mw.PayloadFunc(data) {
			claims[k] = v
		}
	}
	claims["exp"] = expire.Unix()
	claims["orig_iat"] = now.Unix()

	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	signed, err := tok.SignedString(mw.Key)
	if err != nil {
		mw.unauthorized(c, http.StatusUnauthorized, err.Error())
		return
	}
	if mw.SendCookie {
		c.SetCookie(mw.CookieName, signed, int(mw.Timeout.Seconds()), "/", mw.CookieDomain, mw.SecureCookie, mw.CookieHTTPOnly)
	}
	c.JSON(http.StatusOK, gin.H{
		"code":   http.StatusOK,
		"token":  signed,
		"expire": expire.Format(time.RFC3339),
	})
}

// RefreshHandler 在 MaxRefresh 窗口内签发新的 JWT。
func (mw *GinJWTMiddleware) RefreshHandler(c *gin.Context) {
	raw, err := mw.extractToken(c)
	if err != nil {
		mw.unauthorized(c, http.StatusUnauthorized, err.Error())
		return
	}
	claims, err := mw.parseTokenAllowExpired(raw)
	if err != nil {
		mw.unauthorized(c, http.StatusUnauthorized, err.Error())
		return
	}
	now := mw.TimeFunc()
	if origIat, ok := claims.Int64("orig_iat"); ok && mw.MaxRefresh > 0 {
		if now.Unix() > origIat+int64(mw.MaxRefresh.Seconds()) {
			mw.unauthorized(c, http.StatusUnauthorized, ErrExpiredToken.Error())
			return
		}
	}
	expire := now.Add(mw.Timeout)
	out := jwt.MapClaims{}
	for k, v := range claims {
		out[k] = v
	}
	out["exp"] = expire.Unix()
	out["orig_iat"] = now.Unix()
	signed, err := jwt.NewWithClaims(jwt.SigningMethodHS256, out).SignedString(mw.Key)
	if err != nil {
		mw.unauthorized(c, http.StatusUnauthorized, err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"code":   http.StatusOK,
		"token":  signed,
		"expire": expire.Format(time.RFC3339),
	})
}

// LogoutHandler 清理可选 JWT Cookie。
func (mw *GinJWTMiddleware) LogoutHandler(c *gin.Context) {
	if mw.SendCookie {
		c.SetCookie(mw.CookieName, "", -1, "/", mw.CookieDomain, mw.SecureCookie, mw.CookieHTTPOnly)
	}
	c.JSON(http.StatusOK, gin.H{"code": http.StatusOK})
}

func (mw *GinJWTMiddleware) unauthorized(c *gin.Context, code int, msg string) {
	c.Header("WWW-Authenticate", "JWT realm="+mw.Realm)
	mw.Unauthorized(c, code, msg)
	c.Abort()
}

func (mw *GinJWTMiddleware) extractToken(c *gin.Context) (string, error) {
	methods := strings.Split(mw.TokenLookup, ",")
	var tok string
	for _, m := range methods {
		if tok != "" {
			break
		}
		parts := strings.SplitN(strings.TrimSpace(m), ":", 2)
		if len(parts) != 2 {
			continue
		}
		source, key := strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
		switch source {
		case "header":
			auth := c.Request.Header.Get(key)
			if auth == "" {
				continue
			}
			segs := strings.SplitN(auth, " ", 2)
			if len(segs) != 2 || !strings.EqualFold(segs[0], mw.TokenHeadName) {
				return "", ErrInvalidAuthHeader
			}
			tok = strings.TrimSpace(segs[1])
		case "query":
			tok = c.Query(key)
		case "cookie":
			tok, _ = c.Cookie(key)
		}
	}
	if tok == "" {
		return "", ErrEmptyAuthHeader
	}
	return tok, nil
}

func (mw *GinJWTMiddleware) parseToken(raw string) (MapClaims, error) {
	tok, err := jwt.Parse(raw, func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, ErrInvalidAuthHeader
		}
		return mw.Key, nil
	}, jwt.WithTimeFunc(mw.TimeFunc))
	if err != nil {
		if errors.Is(err, jwt.ErrTokenExpired) {
			return nil, ErrExpiredToken
		}
		return nil, err
	}
	mc, ok := tok.Claims.(jwt.MapClaims)
	if !ok || !tok.Valid {
		return nil, ErrFailedAuthentication
	}
	out := make(MapClaims, len(mc))
	for k, v := range mc {
		out[k] = v
	}
	return out, nil
}

func (mw *GinJWTMiddleware) parseTokenAllowExpired(raw string) (MapClaims, error) {
	tok, err := jwt.Parse(raw, func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, ErrInvalidAuthHeader
		}
		return mw.Key, nil
	}, jwt.WithoutClaimsValidation())
	if err != nil {
		return nil, err
	}
	mc, ok := tok.Claims.(jwt.MapClaims)
	if !ok {
		return nil, ErrFailedAuthentication
	}
	out := make(MapClaims, len(mc))
	for k, v := range mc {
		out[k] = v
	}
	return out, nil
}

// ExtractClaims 从 gin.Context 读取 MapClaims。
func ExtractClaims(c *gin.Context) MapClaims {
	if c == nil {
		return make(MapClaims)
	}
	v, exists := c.Get(JwtPayloadKey)
	if !exists {
		return make(MapClaims)
	}
	if claims, ok := v.(MapClaims); ok {
		return claims
	}
	return make(MapClaims)
}

// WriteTokenSessionContext 将 token.TokenSession 写入 gin.Context 供 jwtauth/user 读取。
// 保留 deptid/deptId 与 deptkey/deptName 双写及 int64 精度。
func WriteTokenSessionContext(c *gin.Context, rawAccessToken string, s *token.TokenSession) {
	if c == nil || s == nil {
		return
	}
	claims := MapClaims{
		IdentityKey:  s.UserID,
		NiceKey:      s.Username,
		RoleIdKey:    s.RoleID,
		RoleKey:      s.RoleKey,
		RoleNameKey:  s.RoleName,
		DataScopeKey: s.DataScope,
		DeptIdLower:  s.DeptID,
		DeptId:       s.DeptID,
		DeptKey:      s.DeptName,
		DeptName:     s.DeptName,
		"exp":        s.AccessExpireAt / 1000,
	}
	c.Set(JwtPayloadKey, claims)
	c.Set(IdentityKey, claims)
	c.Set(RawTokenContextKey, rawAccessToken)
}
