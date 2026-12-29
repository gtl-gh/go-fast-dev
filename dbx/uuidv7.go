package dbx

import (
	"crypto/rand"
	"encoding/binary"
	"fmt"
	mathrand "math/rand/v2"
	"sync"
	"time"
)

const (
	// RFC 9562 rand_a 为 12 位单调计数器，最大值为 4095。
	maxUUIDv7Seq = 0x0fff
)

// UUIDv7Generator 按 RFC 9562 Section 6.2 生成单调递增的 UUID v7 字符串。
// 并发安全：内部互斥锁保护 (lastMs, seq) 与 ChaCha8 随机源。
type UUIDv7Generator struct {
	mu     sync.Mutex
	clock  func() time.Time
	rng    *mathrand.ChaCha8
	lastMs int64
	seq    uint16
}

// NewUUIDv7Generator 创建 UUID v7 生成器，clock 为 nil 时默认使用 time.Now。
func NewUUIDv7Generator(clock func() time.Time) *UUIDv7Generator {
	if clock == nil {
		clock = time.Now
	}
	var seed [32]byte
	if _, err := rand.Read(seed[:]); err != nil {
		// 仅在操作系统 CSPRNG 故障的极端场景下拒绝静默退化为全零种子。
		panic(fmt.Sprintf("dbx: crypto/rand seed failed: %v", err))
	}
	return &UUIDv7Generator{
		clock: clock,
		rng:   mathrand.NewChaCha8(seed),
	}
}

var defaultUUIDv7 = NewUUIDv7Generator(nil)

// NewUUIDv7 使用默认生成器返回新的单调 UUID v7（小写标准 8-4-4-4-12 格式）。
func NewUUIDv7() string {
	return defaultUUIDv7.New()
}

// New 生成下一个严格单调递增的 UUID v7 字符串。
// 当系统时钟发生回拨时，维持 lastMs 并继续递增 12-bit 序列号（溢出时借位 lastMs++），
// 确保同毫秒与回拨场景下均保持严格有序且不撞号。
func (g *UUIDv7Generator) New() string {
	var b [16]byte

	g.mu.Lock()
	nowMs := g.clock().UnixMilli()
	if nowMs < 0 {
		nowMs = 0
	}
	if nowMs > g.lastMs {
		g.lastMs = nowMs
		// 新毫秒使用随机起始低位降低跨节点碰撞概率，同时预留高位避免首步溢出。
		var r [2]byte
		_, _ = g.rng.Read(r[:])
		g.seq = binary.BigEndian.Uint16(r[:]) & 0x07ff
	} else {
		g.seq++
		if g.seq > maxUUIDv7Seq {
			g.lastMs++
			g.seq = 0
		}
	}
	ms := uint64(g.lastMs)
	seq := g.seq
	_, _ = g.rng.Read(b[8:])
	g.mu.Unlock()

	// 48-bit Unix epoch milliseconds (big-endian)
	b[0] = byte(ms >> 40)
	b[1] = byte(ms >> 32)
	b[2] = byte(ms >> 24)
	b[3] = byte(ms >> 16)
	b[4] = byte(ms >> 8)
	b[5] = byte(ms)

	// version 7 (0111) + 12-bit monotonic rand_a
	b[6] = 0x70 | byte((seq>>8)&0x0f)
	b[7] = byte(seq & 0xff)

	// variant RFC 9562 (10xx)
	b[8] = (b[8] & 0x3f) | 0x80

	return formatUUID(b)
}

const hexDigits = "0123456789abcdef"

func formatUUID(b [16]byte) string {
	var out [36]byte
	out[8] = '-'
	out[13] = '-'
	out[18] = '-'
	out[23] = '-'
	dst := [16]int{0, 2, 4, 6, 9, 11, 14, 16, 19, 21, 24, 26, 28, 30, 32, 34}
	for i, v := range b {
		idx := dst[i]
		out[idx] = hexDigits[v>>4]
		out[idx+1] = hexDigits[v&0x0f]
	}
	return string(out[:])
}
