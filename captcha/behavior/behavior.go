package behavior

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/jpeg"
	_ "image/png"
	"io/fs"
	"path"
	"strings"
	"time"

	goredis "github.com/redis/go-redis/v9"
	"github.com/wenlng/go-captcha/v2/slide"

	"github.com/gtl-gh/go-fast-dev/dbx"
	"github.com/gtl-gh/go-fast-dev/errx"
)

// verifySlideScript 在单段 Lua 内完成服务端耗时硬下限检查、容差比对、命中即删与错 3 次作废。
// KEYS[1]: bcap:{challengeID}
// ARGV[1]: submittedX
// ARGV[2]: tolerancePX
// ARGV[3]: nowMs
// ARGV[4]: minElapsedMs
// ARGV[5]: maxAttempts
// 返回值：1 校验成功并销毁；0 错位置或不存在/过期；-1 超过重试上限已作废；-2 低于服务端耗时下限（瞬移脚本）。
var verifySlideScript = goredis.NewScript(`
local rawX = redis.call('HGET', KEYS[1], 'x')
local rawIssued = redis.call('HGET', KEYS[1], 'issued_at')
if not rawX or not rawIssued then return 0 end

local nowMs = tonumber(ARGV[3])
local issuedAt = tonumber(rawIssued)
if (nowMs - issuedAt) < tonumber(ARGV[4]) then
  local attempts = redis.call('HINCRBY', KEYS[1], 'attempts', 1)
  if attempts >= tonumber(ARGV[5]) then
    redis.call('DEL', KEYS[1])
    return -1
  end
  return -2
end

local targetX = tonumber(rawX)
local submittedX = tonumber(ARGV[1])
if math.abs(submittedX - targetX) <= tonumber(ARGV[2]) then
  redis.call('DEL', KEYS[1])
  return 1
end

local attempts = redis.call('HINCRBY', KEYS[1], 'attempts', 1)
if attempts >= tonumber(ARGV[5]) then
  redis.call('DEL', KEYS[1])
  return -1
end
return 0
`)

// Challenge 是签发给前端 Vue / UniApp 的滑块验证载荷。
type Challenge struct {
	ChallengeID string `json:"challenge_id"`
	MasterImage string `json:"master_image"` // Base64 Data URL (JPEG)
	TileImage   string `json:"tile_image"`   // Base64 Data URL (PNG)
	TileX       int    `json:"tile_x"`
	TileY       int    `json:"tile_y"`
	TileWidth   int    `json:"tile_width"`
	TileHeight  int    `json:"tile_height"`
}

// VerifyPayload 是前端提交并经 HumanVerifier.Verify 解码的验证载荷。
type VerifyPayload struct {
	ChallengeID string       `json:"challenge_id"`
	X           int64        `json:"x"`
	Y           int64        `json:"y"`
	Track       []TrackPoint `json:"track"`
}

// SlideService 提供纯内存资源预加载的滑块行为验证（实现 captcha.HumanVerifier）。
// 并发安全：底图与拼图模板在构造期只读预加载，校验依赖 Redis Lua 原子脚本。
type SlideService struct {
	client goredis.UniversalClient
	cfg    Config
	capt   slide.Captcha
	clock  func() time.Time
}

// NewSlideService 创建滑块行为验证服务并一次性预加载内存绘图资源。
func NewSlideService(client goredis.UniversalClient, cfg Config, clock func() time.Time) (*SlideService, error) {
	if client == nil {
		return nil, errors.New("behavior: nil redis client")
	}
	cfg.SetDefaults()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if clock == nil {
		clock = time.Now
	}

	bgs := cfg.Backgrounds
	if len(bgs) == 0 {
		bgs = []image.Image{
			buildGradientBackground(300, 200, color.NRGBA{30, 64, 175, 255}, color.NRGBA{56, 189, 248, 255}),
			buildGradientBackground(300, 200, color.NRGBA{15, 118, 110, 255}, color.NRGBA{134, 239, 172, 255}),
		}
	}
	graphs := cfg.GraphImages
	if len(graphs) == 0 {
		graphs = []*slide.GraphImage{buildPuzzleGraph(50, 50)}
	}

	builder := slide.NewBuilder()
	builder.SetResources(
		slide.WithBackgrounds(bgs),
		slide.WithGraphImages(graphs),
	)
	capt := builder.Make()

	return &SlideService{
		client: client,
		cfg:    cfg,
		capt:   capt,
		clock:  clock,
	}, nil
}

// Generate 生成新的滑块验证挑战并将答案与服务端 issued_at 写入 Redis Hash。
// 生产挂载生成 HTTP 接口时，须配合 web 匿名 IP 限流防滥用绘图 CPU。
func (s *SlideService) Generate(ctx context.Context) (*Challenge, error) {
	data, err := s.capt.Generate()
	if err != nil {
		return nil, err
	}
	block := data.GetData()
	masterB64, err := data.GetMasterImage().ToBase64()
	if err != nil {
		return nil, err
	}
	tileB64, err := data.GetTileImage().ToBase64()
	if err != nil {
		return nil, err
	}

	id := dbx.NewUUIDv7()
	key := s.cfg.Prefix + ":" + id
	nowMs := s.clock().UnixMilli()
	pipe := s.client.TxPipeline()
	pipe.HSet(ctx, key, "x", block.X, "y", block.Y, "attempts", 0, "issued_at", nowMs)
	pipe.Expire(ctx, key, s.cfg.TTL)
	if _, err := pipe.Exec(ctx); err != nil {
		return nil, err
	}

	return &Challenge{
		ChallengeID: id,
		MasterImage: masterB64,
		TileImage:   tileB64,
		TileX:       block.TileX,
		TileY:       block.TileY,
		TileWidth:   block.Width,
		TileHeight:  block.Height,
	}, nil
}

// Verify 实现 captcha.HumanVerifier SPI（解析 JSON token 并校验轨迹与 Redis Lua 原子结果）。
func (s *SlideService) Verify(ctx context.Context, token string, _ string) error {
	var p VerifyPayload
	if err := json.Unmarshal([]byte(token), &p); err != nil {
		return errx.ErrBadRequest.WithCode(errx.CodeCaptchaInvalid).WithMessage("行为验证参数格式错误")
	}
	return s.VerifyPayload(ctx, p)
}

// VerifyPayload 校验滑块轨迹方差、服务端耗时硬下限与目标坐标容差。
func (s *SlideService) VerifyPayload(ctx context.Context, p VerifyPayload) error {
	id := strings.TrimSpace(p.ChallengeID)
	if id == "" {
		return errx.ErrBadRequest.WithCode(errx.CodeCaptchaInvalid).WithMessage("验证编号不能为空")
	}
	if err := ValidateTrajectory(p.Track, s.cfg.MinTrackPts, s.cfg.MinTrackDurMs, s.cfg.MinVariance); err != nil {
		return errx.ErrBadRequest.WithCode(errx.CodeCaptchaInvalid).WithMessage("行为轨迹校验未通过")
	}

	key := s.cfg.Prefix + ":" + id
	res, err := verifySlideScript.Run(ctx, s.client, []string{key},
		p.X, s.cfg.TolerancePX, s.clock().UnixMilli(), s.cfg.MinElapsedMs, s.cfg.MaxAttempts,
	).Int64()
	if err != nil {
		return errx.ErrInternal.WithCause(err)
	}
	switch res {
	case 1:
		return nil
	case -1:
		return errx.ErrBadRequest.WithCode(errx.CodeCaptchaExhausted).WithMessage("验证失败次数过多，请刷新重试")
	case -2:
		return errx.ErrBadRequest.WithCode(errx.CodeCaptchaInvalid).WithMessage("操作过快，请重试")
	default:
		return errx.ErrBadRequest.WithCode(errx.CodeCaptchaInvalid).WithMessage("验证未通过或已过期")
	}
}

// LoadBackgroundsFromFS 从 fs.FS（如 embed.FS 或 os.DirFS）一次性预加载 PNG/JPEG 背景图库。
// 建议在服务启动期调用一次并传入 Config.Backgrounds，严禁按请求读盘。
func LoadBackgroundsFromFS(fsys fs.FS, dir string) ([]image.Image, error) {
	if fsys == nil {
		return nil, errors.New("behavior: nil fs.FS")
	}
	dir = strings.TrimSpace(dir)
	if dir == "" {
		dir = "."
	}
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, err
	}
	imgs := make([]image.Image, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		ext := strings.ToLower(path.Ext(entry.Name()))
		if ext != ".png" && ext != ".jpg" && ext != ".jpeg" {
			continue
		}
		f, err := fsys.Open(path.Join(dir, entry.Name()))
		if err != nil {
			return nil, err
		}
		img, _, decErr := image.Decode(f)
		_ = f.Close()
		if decErr != nil {
			return nil, fmt.Errorf("behavior: decode %s: %w", entry.Name(), decErr)
		}
		imgs = append(imgs, img)
	}
	if len(imgs) == 0 {
		return nil, errors.New("behavior: no PNG/JPEG background images found")
	}
	return imgs, nil
}

func buildGradientBackground(w, h int, c1, c2 color.NRGBA) image.Image {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		ty := float64(y) / float64(h)
		for x := 0; x < w; x++ {
			tx := float64(x) / float64(w)
			t := (tx + ty) * 0.5
			r := uint8(float64(c1.R)*(1-t) + float64(c2.R)*t)
			g := uint8(float64(c1.G)*(1-t) + float64(c2.G)*t)
			b := uint8(float64(c1.B)*(1-t) + float64(c2.B)*t)
			// 叠加轻量几何纹路降低纯色背景识别难度。
			if ((x/20)+(y/20))%2 == 0 {
				if r < 245 {
					r += 10
				}
			}
			img.SetNRGBA(x, y, color.NRGBA{R: r, G: g, B: b, A: 255})
		}
	}
	return img
}

func buildPuzzleGraph(w, h int) *slide.GraphImage {
	overlay := image.NewNRGBA(image.Rect(0, 0, w, h))
	shadow := image.NewNRGBA(image.Rect(0, 0, w, h))
	mask := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			border := x < 2 || x >= w-2 || y < 2 || y >= h-2
			if border {
				overlay.SetNRGBA(x, y, color.NRGBA{255, 255, 255, 220})
			} else {
				overlay.SetNRGBA(x, y, color.NRGBA{255, 255, 255, 40})
			}
			shadow.SetNRGBA(x, y, color.NRGBA{0, 0, 0, 120})
			mask.SetNRGBA(x, y, color.NRGBA{0, 0, 0, 255})
		}
	}
	return &slide.GraphImage{
		OverlayImage: overlay,
		ShadowImage:  shadow,
		MaskImage:    mask,
	}
}
