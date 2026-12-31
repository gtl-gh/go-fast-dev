// Package user 提供从 gin.Context 安全读取 JWT 用户身份信息的快捷函数。
package user

import (
	"github.com/gin-gonic/gin"

	"github.com/gtl-gh/go-fast-dev/core/jwtauth"
	"github.com/gtl-gh/go-fast-dev/core/pkg"
)

func claimString(v any) (string, bool) {
	s, ok := v.(string)
	return s, ok
}

// ExtractClaims 从 gin.Context 读取 jwtauth.MapClaims。
func ExtractClaims(c *gin.Context) jwtauth.MapClaims {
	return jwtauth.ExtractClaims(c)
}

// Get 读取指定 claim 原值。
func Get(c *gin.Context, key string) any {
	return ExtractClaims(c)[key]
}

// GetUserId 读取用户 ID。
func GetUserId(c *gin.Context) int {
	if id, ok := ExtractClaims(c).Int64(jwtauth.IdentityKey); ok {
		return int(id)
	}
	return 0
}

// GetUserIdStr 读取用户 ID 字符串形式。
func GetUserIdStr(c *gin.Context) string {
	if id, ok := ExtractClaims(c).Int64(jwtauth.IdentityKey); ok {
		return pkg.Int64ToString(id)
	}
	return ""
}

// GetUserName 读取用户名。
func GetUserName(c *gin.Context) string {
	if s, ok := claimString(ExtractClaims(c)[jwtauth.NiceKey]); ok {
		return s
	}
	return ""
}

// GetRoleName 读取角色标识（rolekey）。
func GetRoleName(c *gin.Context) string {
	if s, ok := claimString(ExtractClaims(c)[jwtauth.RoleKey]); ok {
		return s
	}
	return ""
}

// GetRoleId 读取角色 ID。
func GetRoleId(c *gin.Context) int {
	if id, ok := ExtractClaims(c).Int64(jwtauth.RoleIdKey); ok {
		return int(id)
	}
	return 0
}

// GetDeptId 读取部门 ID（优先小写 deptid，兼容 deptId）。
func GetDeptId(c *gin.Context) int {
	claims := ExtractClaims(c)
	if id, ok := claims.Int64(jwtauth.DeptIdLower); ok {
		return int(id)
	}
	if id, ok := claims.Int64(jwtauth.DeptId); ok {
		return int(id)
	}
	return 0
}

// GetDeptName 读取部门名称（优先 deptkey，兼容 deptName）。
func GetDeptName(c *gin.Context) string {
	claims := ExtractClaims(c)
	if s, ok := claimString(claims[jwtauth.DeptKey]); ok {
		return s
	}
	if s, ok := claimString(claims[jwtauth.DeptName]); ok {
		return s
	}
	return ""
}
