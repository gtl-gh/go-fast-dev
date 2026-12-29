package goadmin

import (
	"github.com/gin-gonic/gin"
	"github.com/go-admin-team/go-admin-core/v2/jwtauth"

	"github.com/gtl-gh/go-fast-dev/token"
)

// RawTokenContextKey 是 go-admin-core/v2/jwtauth 约定的原始 JWT 字符串上下文键。
const RawTokenContextKey = "JWT_TOKEN"

// WriteGoAdminContext 将 token.TokenSession 精确桥接到 go-admin-core/v2/jwtauth 约定。
// 必须避开上游原生 3 个坑：
//  1. JwtPayloadKey 必须是精确 jwtauth.MapClaims 类型（user/user.go 无保护断言，否则 panic）；
//  2. deptid/deptId 与 deptkey/deptName 必须双写（常量与 user.Get* 读取键名大小写不一致）；
//  3. identity/roleid/deptid 必须是 int64（防止大整数转 float64 丢失精度）。
func WriteGoAdminContext(c *gin.Context, rawAccessToken string, s *token.TokenSession) {
	if c == nil || s == nil {
		return
	}
	claims := jwtauth.MapClaims{
		"identity":  s.UserID,
		"nice":      s.Username,
		"roleid":    s.RoleID,
		"rolekey":   s.RoleKey, // user.GetRoleName 实际读取 "rolekey"
		"rolename":  s.RoleName,
		"datascope": s.DataScope,
		"deptid":    s.DeptID,   // user.GetDeptId 读小写
		"deptId":    s.DeptID,   // jwtauth.DeptId 常量
		"deptkey":   s.DeptName, // user.GetDeptName 读 "deptkey"
		"deptName":  s.DeptName, // jwtauth.DeptName 常量
		"exp":       s.AccessExpireAt / 1000,
	}
	c.Set(jwtauth.JwtPayloadKey, claims)
	c.Set(jwtauth.IdentityKey, claims)
	c.Set(RawTokenContextKey, rawAccessToken)
}
