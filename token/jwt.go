package token

import (
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	tokenTypeAccess  = "access"
	tokenTypeRefresh = "refresh"
)

// Claims 是唯一 JWTCodec 签发与解析的强类型载荷。
type Claims struct {
	UserID    int64  `json:"uid"`
	SessionID string `json:"sid"`
	ClientID  string `json:"cid,omitempty"`
	TokenType string `json:"typ"`
	jwt.RegisteredClaims
}

// JWTCodec 强制使用 HS512、严格校验 iss/aud/tokenType 与时钟偏移容忍。
// 并发安全：构建后仅读取不可变字段。
type JWTCodec struct {
	secret   []byte
	issuer   string
	audience string
	leeway   time.Duration
	clock    func() time.Time
}

// NewJWTCodec 创建唯一 JWT 编解码器。
func NewJWTCodec(cfg Config, clock func() time.Time) (*JWTCodec, error) {
	if len([]byte(cfg.Secret)) < MinHS512SecretBytes {
		return nil, errors.New("token: HS512 secret must be at least 64 bytes")
	}
	if clock == nil {
		clock = time.Now
	}
	return &JWTCodec{
		secret:   []byte(cfg.Secret),
		issuer:   cfg.Issuer,
		audience: cfg.Audience,
		leeway:   cfg.Leeway,
		clock:    clock,
	}, nil
}

// SignAccess 签发 Access Token。
func (j *JWTCodec) SignAccess(uid int64, sid, cid, jti string, exp time.Time) (string, error) {
	return j.sign(uid, sid, cid, jti, tokenTypeAccess, exp)
}

// SignRefresh 签发 Refresh Token。
func (j *JWTCodec) SignRefresh(uid int64, sid, cid, jti string, exp time.Time) (string, error) {
	return j.sign(uid, sid, cid, jti, tokenTypeRefresh, exp)
}

func (j *JWTCodec) sign(uid int64, sid, cid, jti, typ string, exp time.Time) (string, error) {
	now := j.clock()
	claims := Claims{
		UserID:    uid,
		SessionID: sid,
		ClientID:  cid,
		TokenType: typ,
		RegisteredClaims: jwt.RegisteredClaims{
			ID:        jti,
			Issuer:    j.issuer,
			Audience:  jwt.ClaimStrings{j.audience},
			IssuedAt:  jwt.NewNumericDate(now),
			NotBefore: jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(exp),
		},
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodHS512, claims)
	return tok.SignedString(j.secret)
}

// ParseAccess 解析并严格校验 Access Token（强制 HS512 与 tokenType == "access"）。
func (j *JWTCodec) ParseAccess(raw string) (*Claims, error) {
	return j.parse(raw, tokenTypeAccess, false)
}

// ParseAccessAllowExpired 解析 Access Token 但允许其过期（仅用于登出时定位 sessionID）。
func (j *JWTCodec) ParseAccessAllowExpired(raw string) (*Claims, error) {
	return j.parse(raw, tokenTypeAccess, true)
}

// ParseRefresh 解析并严格校验 Refresh Token（强制 HS512 与 tokenType == "refresh"）。
func (j *JWTCodec) ParseRefresh(raw string) (*Claims, error) {
	return j.parse(raw, tokenTypeRefresh, false)
}

func (j *JWTCodec) parse(raw, expectedType string, allowExpired bool) (*Claims, error) {
	opts := []jwt.ParserOption{
		jwt.WithValidMethods([]string{jwt.SigningMethodHS512.Alg()}),
		jwt.WithIssuer(j.issuer),
		jwt.WithAudience(j.audience),
		jwt.WithLeeway(j.leeway),
		jwt.WithTimeFunc(j.clock),
	}
	if allowExpired {
		opts = append(opts, jwt.WithoutClaimsValidation())
	}

	var claims Claims
	tok, err := jwt.ParseWithClaims(raw, &claims, func(t *jwt.Token) (any, error) {
		return j.secret, nil
	}, opts...)
	if err != nil || !tok.Valid {
		return nil, fmt.Errorf("invalid %s token: %w", expectedType, err)
	}
	if claims.Issuer != j.issuer || !hasAudience(claims.Audience, j.audience) {
		return nil, errors.New("token: issuer or audience mismatch")
	}
	if claims.TokenType != expectedType {
		return nil, errors.New("token: token type mismatch")
	}
	if claims.UserID <= 0 || claims.SessionID == "" || claims.ID == "" {
		return nil, errors.New("token: missing required claims")
	}
	return &claims, nil
}

func hasAudience(auds jwt.ClaimStrings, want string) bool {
	for _, a := range auds {
		if a == want {
			return true
		}
	}
	return false
}
