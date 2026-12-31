// Package pkg 提供通用常量与基础工具函数（时间、密码哈希、请求 ID、ORM 上下文提取、文件读写、带超时 HTTP GET 等）。
package pkg

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

const (
	// TrafficKey 是请求链路 ID 的上下文/Header 键。
	TrafficKey = "X-Request-Id"
	// LoggerKey 是请求级 Logger 的 gin.Context 键。
	LoggerKey = "_go-fast-dev-logger-request"
	// DefaultHTTPTimeout 是 Get/Post 默认请求超时，防止无超时连接泄露。
	DefaultHTTPTimeout = 30 * time.Second
	// MaxHTTPBodyBytes 是 Get/Post 默认响应读取上限（16 MiB）。
	MaxHTTPBodyBytes = 16 << 20
)

// Mode 表示服务运行模式。
type Mode string

const (
	// ModeDev 开发模式。
	ModeDev Mode = "dev"
	// ModeTest 测试模式。
	ModeTest Mode = "test"
	// ModeProd 生产模式。
	ModeProd Mode = "prod"
)

// String 返回运行模式字符串。
func (e Mode) String() string { return string(e) }

var errDBNotInContext = errors.New("db connect not exist")

// GetOrm 从 gin.Context 提取绑定当前请求的 *gorm.DB。
func GetOrm(c *gin.Context) (*gorm.DB, error) {
	if c == nil {
		return nil, errDBNotInContext
	}
	idb, exist := c.Get("db")
	if !exist {
		return nil, errDBNotInContext
	}
	db, ok := idb.(*gorm.DB)
	if !ok || db == nil {
		return nil, errDBNotInContext
	}
	return db, nil
}

// GenerateMsgIDFromContext 从请求头或 gin.Context 读取/生成唯一请求追踪 ID。
func GenerateMsgIDFromContext(c *gin.Context) string {
	if c == nil {
		return generateUUIDLike()
	}
	if id := c.GetString(TrafficKey); id != "" {
		return id
	}
	if c.Request != nil {
		if id := c.Request.Header.Get(TrafficKey); id != "" {
			c.Set(TrafficKey, id)
			return id
		}
		if id := c.Request.Header.Get(strings.ToLower(TrafficKey)); id != "" {
			c.Set(TrafficKey, id)
			return id
		}
	}
	id := generateUUIDLike()
	c.Set(TrafficKey, id)
	return id
}

func generateUUIDLike() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// CompareHashAndPassword 校验明文密码与 bcrypt 哈希是否匹配。
func CompareHashAndPassword(hashedPassword, plainPassword string) (bool, error) {
	err := bcrypt.CompareHashAndPassword([]byte(hashedPassword), []byte(plainPassword))
	if err != nil {
		if errors.Is(err, bcrypt.ErrMismatchedHashAndPassword) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

const randomCharset = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"

func generateRandString(length int) string {
	if length <= 0 {
		return ""
	}
	out := make([]byte, length)
	max := big.NewInt(int64(len(randomCharset)))
	for i := range out {
		n, err := rand.Int(rand.Reader, max)
		if err != nil {
			out[i] = randomCharset[int(time.Now().UnixNano()+int64(i))%len(randomCharset)]
			continue
		}
		out[i] = randomCharset[n.Int64()]
	}
	return string(out)
}

// GenerateRandomKey20 生成 20 位加密安全随机字符串。
func GenerateRandomKey20() string { return generateRandString(20) }

// GenerateRandomKey16 生成 16 位加密安全随机字符串。
func GenerateRandomKey16() string { return generateRandString(16) }

// GenerateRandomKey6 生成 6 位加密安全随机字符串。
func GenerateRandomKey6() string { return generateRandString(6) }

// SetPassword 使用 bcrypt 对加盐密码生成哈希。
func SetPassword(password, salt string) (string, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(password+salt), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return string(hash), nil
}

// GetCurrentTime 返回当前本地时间。
func GetCurrentTime() time.Time { return time.Now() }

// GetCurrentTimeStr 返回格式化后的当前本地时间字符串。
func GetCurrentTimeStr() string { return time.Now().Format("2006-01-02 15:04:05") }

// StringToInt 将字符串转换为整数。
func StringToInt(e string) (int, error) { return strconv.Atoi(strings.TrimSpace(e)) }

// IntToString 将整数转换为字符串。
func IntToString(e int) string { return strconv.Itoa(e) }

// Int64ToString 将 int64 转换为字符串。
func Int64ToString(e int64) string { return strconv.FormatInt(e, 10) }

// Round 对浮点数按指定小数位数四舍五入。
func Round(f float64, n int) float64 {
	p := math.Pow10(n)
	return math.Trunc((f+0.5/p)*p) / p
}

// StructToJsonStr 将结构体序列化为 JSON 字符串。
func StructToJsonStr(e any) (string, error) {
	b, err := json.Marshal(e)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// Green 返回绿色 ANSI 着色文本。
func Green(msg string) string { return "\033[1;32m" + msg + "\033[0m" }

// Red 返回红色 ANSI 着色文本。
func Red(msg string) string { return "\033[1;31m" + msg + "\033[0m" }

// Yellow 返回黄色 ANSI 着色文本。
func Yellow(msg string) string { return "\033[1;33m" + msg + "\033[0m" }

// PathCreate 递归创建目录（若不存在）。
func PathCreate(dir string) error {
	if PathExist(dir) {
		return nil
	}
	return os.MkdirAll(dir, 0o750)
}

// PathExist 判断文件或目录是否存在。
func PathExist(addr string) bool {
	_, err := os.Stat(addr)
	return err == nil
}

// FileCreate 创建或截断文件并写入缓冲区内容。
func FileCreate(content bytes.Buffer, name string) error {
	if dir := filepath.Dir(name); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return err
		}
	}
	f, err := os.Create(name)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	_, err = f.Write(content.Bytes())
	return err
}

// GetFileSize 返回文件字节大小，失败时返回 0。
func GetFileSize(filename string) int64 {
	info, err := os.Stat(filename)
	if err != nil {
		return 0
	}
	return info.Size()
}

// GetCurrentPath 返回当前工作目录。
func GetCurrentPath() string {
	dir, err := os.Getwd()
	if err != nil {
		return ""
	}
	return dir
}

// GetLocalHost 返回首个非回环 IPv4 地址，无匹配时返回 127.0.0.1。
func GetLocalHost() string {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return "127.0.0.1"
	}
	for _, addr := range addrs {
		if ipNet, ok := addr.(*net.IPNet); ok && !ipNet.IP.IsLoopback() {
			if ip4 := ipNet.IP.To4(); ip4 != nil {
				return ip4.String()
			}
		}
	}
	return "127.0.0.1"
}

// GetLocation 预留的 IP 归属地查询入口（默认返回空字符串，避免隐式外网请求）。
func GetLocation(_, _ string) string { return "" }

// Get 执行带超时与响应体上限保护的 HTTP GET 请求。
func Get(url string) (string, error) {
	client := &http.Client{Timeout: DefaultHTTPTimeout}
	resp, err := client.Get(url)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxHTTPBodyBytes+1))
	if err != nil {
		return "", err
	}
	if int64(len(body)) > MaxHTTPBodyBytes {
		return "", fmt.Errorf("pkg: response body exceeds %d bytes", MaxHTTPBodyBytes)
	}
	return string(body), nil
}

// Post 执行带超时与响应体上限保护的 HTTP POST 请求。
func Post(url string, data any, contentType string) ([]byte, error) {
	raw, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	if contentType == "" {
		contentType = "application/json"
	}
	client := &http.Client{Timeout: DefaultHTTPTimeout}
	resp, err := client.Post(url, contentType, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxHTTPBodyBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > MaxHTTPBodyBytes {
		return nil, fmt.Errorf("pkg: response body exceeds %d bytes", MaxHTTPBodyBytes)
	}
	return body, nil
}

// Translate 按同名且类型可转换的导出字段将 form 拷贝至 to。
func Translate(form, to any) {
	if form == nil || to == nil {
		return
	}
	fType := reflect.TypeOf(form)
	fValue := reflect.ValueOf(form)
	if fType.Kind() == reflect.Ptr {
		if fValue.IsNil() {
			return
		}
		fType = fType.Elem()
		fValue = fValue.Elem()
	}
	tType := reflect.TypeOf(to)
	tValue := reflect.ValueOf(to)
	if tType.Kind() != reflect.Ptr || tValue.IsNil() {
		return
	}
	tType = tType.Elem()
	tValue = tValue.Elem()
	if fType.Kind() != reflect.Struct || tType.Kind() != reflect.Struct {
		return
	}
	for i := 0; i < fType.NumField(); i++ {
		if !fType.Field(i).IsExported() {
			continue
		}
		for j := 0; j < tType.NumField(); j++ {
			if fType.Field(i).Name == tType.Field(j).Name &&
				tValue.Field(j).CanSet() &&
				fType.Field(i).Type.ConvertibleTo(tType.Field(j).Type) {
				tValue.Field(j).Set(fValue.Field(i).Convert(tType.Field(j).Type))
			}
		}
	}
}
