package auth

// 图形验证码（2026-12-09）：只保护「发短信」这个动作，不保护登录本身。
//
// 设计依据《供应商短信验证码接入方案-20261202.md》§4.5：
//   · 零新依赖：标准库 image + image/png + 内置 5×7 点阵字模，不引 captcha 库、不引 x/image；
//   · 存储复用 pkg/cache.Cache（进程内存），key = gcap:{id}，TTL 2 分钟；
//   · 答案统一小写存、比对时统一转小写（前端"不区分大小写"）；
//   · **一次性**：校验（不论对错）即删，避免同一张图被反复试。
//
// 为什么错也删：如果不删，攻击者可以对同一张图暴力枚举 4 位答案；删掉后每张图只有一次机会。

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math/big"
	"strings"
	"time"

	"model_bss/pkg/cache"
)

// CaptchaTTL 是图形码有效期（产品口径 2 分钟）。
const CaptchaTTL = 2 * time.Minute

// captchaKeyPrefix 与设计文档一致：gcap:{id}。
const captchaKeyPrefix = "gcap:"

// captchaAlphabet 去掉易混字符（0/o/1/i/l），大小写不敏感（统一小写存）。
const captchaAlphabet = "23456789abcdefghjkmnpqrstuvwxyz"

// captchaLength 4 位：够挡脚本，又不至于让人看不清。
const captchaLength = 4

// CaptchaService 负责签发与校验图形码。
type CaptchaService struct {
	kv  cache.Cache
	now func() time.Time
}

// NewCaptchaService 构造。kv 为 nil 时所有方法退化为「不启用」：
// Issue 返回 ErrCaptchaUnavailable，前端会提示稍后再试——绝不静默放行。
func NewCaptchaService(kv cache.Cache) *CaptchaService {
	return &CaptchaService{kv: kv, now: time.Now}
}

// CaptchaAnswer 是一次签发的结果（答案只留在服务端缓存里）。
type CaptchaAnswer struct {
	ID    string
	Image string // data:image/png;base64,...
}

// Issue 生成一张新图：4 位字符 + 干扰线噪点，返回 id 与 base64 图片。
func (s *CaptchaService) Issue() (*CaptchaAnswer, error) {
	if s == nil || s.kv == nil {
		return nil, ErrCaptchaUnavailable
	}
	code, err := randomCode(captchaLength)
	if err != nil {
		return nil, err
	}
	id, err := randomID()
	if err != nil {
		return nil, err
	}
	png, err := drawCaptcha(code)
	if err != nil {
		return nil, err
	}
	s.kv.Set(captchaKeyPrefix+id, []byte(strings.ToLower(code)), CaptchaTTL)
	return &CaptchaAnswer{ID: id, Image: "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)}, nil
}

// Verify 校验并**消费**图形码（不论对错都删）。id/code 为空直接失败。
func (s *CaptchaService) Verify(id, code string) bool {
	if s == nil || s.kv == nil {
		return false
	}
	id = strings.TrimSpace(id)
	code = strings.TrimSpace(code)
	if id == "" || code == "" {
		return false
	}
	key := captchaKeyPrefix + id
	raw, ok := s.kv.Get(key)
	// 先删再比：并发下第二个人一定拿不到，防同一张图被双花。
	s.kv.Delete(key)
	if !ok {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(string(raw)), code)
}

func randomCode(n int) (string, error) {
	out := make([]byte, 0, n)
	max := big.NewInt(int64(len(captchaAlphabet)))
	for i := 0; i < n; i++ {
		v, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", err
		}
		out = append(out, captchaAlphabet[v.Int64()])
	}
	return string(out), nil
}

func randomID() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// ---- 点阵绘制 ----

// glyph5x7 是 5 宽 7 高的点阵字模：每行一个字节，低 5 位有效（1 表示上色）。
// 只覆盖 captchaAlphabet 用到的字符；大写输入走 ToLower 复用同一份。
var glyph5x7 = map[rune][7]byte{
	'2': {0x1E, 0x11, 0x01, 0x02, 0x04, 0x08, 0x1F},
	'3': {0x1E, 0x11, 0x01, 0x0E, 0x01, 0x11, 0x0E},
	'4': {0x02, 0x06, 0x0A, 0x12, 0x1F, 0x02, 0x02},
	'5': {0x1F, 0x10, 0x1E, 0x01, 0x01, 0x11, 0x0E},
	'6': {0x06, 0x08, 0x10, 0x1E, 0x11, 0x11, 0x0E},
	'7': {0x1F, 0x01, 0x02, 0x04, 0x08, 0x08, 0x08},
	'8': {0x0E, 0x11, 0x11, 0x0E, 0x11, 0x11, 0x0E},
	'9': {0x0E, 0x11, 0x11, 0x0F, 0x01, 0x02, 0x0C},
	'a': {0x00, 0x00, 0x0E, 0x01, 0x0F, 0x11, 0x0F},
	'b': {0x10, 0x10, 0x16, 0x19, 0x11, 0x11, 0x1E},
	'c': {0x00, 0x00, 0x0E, 0x10, 0x10, 0x11, 0x0E},
	'd': {0x01, 0x01, 0x0D, 0x13, 0x11, 0x11, 0x0F},
	'e': {0x00, 0x00, 0x0E, 0x11, 0x1F, 0x10, 0x0E},
	'f': {0x06, 0x09, 0x08, 0x1C, 0x08, 0x08, 0x08},
	'g': {0x00, 0x0F, 0x11, 0x11, 0x0F, 0x01, 0x0E},
	'h': {0x10, 0x10, 0x16, 0x19, 0x11, 0x11, 0x11},
	'j': {0x04, 0x00, 0x0C, 0x04, 0x04, 0x04, 0x18},
	'k': {0x10, 0x10, 0x12, 0x14, 0x18, 0x14, 0x12},
	'm': {0x00, 0x00, 0x1A, 0x15, 0x15, 0x11, 0x11},
	'n': {0x00, 0x00, 0x16, 0x19, 0x11, 0x11, 0x11},
	'p': {0x00, 0x00, 0x1E, 0x11, 0x1E, 0x10, 0x10},
	'q': {0x00, 0x00, 0x0F, 0x11, 0x0F, 0x01, 0x01},
	'r': {0x00, 0x00, 0x16, 0x19, 0x10, 0x10, 0x10},
	't': {0x08, 0x08, 0x1C, 0x08, 0x08, 0x09, 0x06},
	'u': {0x00, 0x00, 0x11, 0x11, 0x11, 0x13, 0x0D},
	'w': {0x00, 0x00, 0x11, 0x11, 0x15, 0x15, 0x0A},
	'x': {0x00, 0x00, 0x11, 0x0A, 0x04, 0x0A, 0x11},
	'y': {0x00, 0x00, 0x11, 0x11, 0x0F, 0x01, 0x0E},
	'z': {0x00, 0x00, 0x1F, 0x02, 0x04, 0x08, 0x1F},
}

// drawCaptcha 画 120×40 的 PNG：4 个字符 + 3 条干扰线 + 噪点。
func drawCaptcha(code string) ([]byte, error) {
	const width, height, scale = 120, 40, 4
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	bg := color.RGBA{0xFF, 0xFF, 0xFF, 0xFF}
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.Set(x, y, bg)
		}
	}
	// 干扰线：3 条，颜色随机、端点随机。
	for i := 0; i < 3; i++ {
		c := randomColor(120, 200)
		x0, y0 := randomInt(width), randomInt(height)
		x1, y1 := randomInt(width), randomInt(height)
		drawLine(img, x0, y0, x1, y1, c)
	}
	// 字符：4 个，每个 5*4=20 宽，留边 10，字符间随机抖动，纵向 ±4。
	lower := strings.ToLower(code)
	left := 10
	for _, r := range lower {
		glyph, ok := glyph5x7[r]
		if !ok {
			continue
		}
		top := 6 + randomInt(5) - 2
		c := randomColor(20, 110)
		for row := 0; row < 7; row++ {
			bits := glyph[row]
			for col := 0; col < 5; col++ {
				if bits&(1<<uint(4-col)) == 0 {
					continue
				}
				for dy := 0; dy < scale; dy++ {
					for dx := 0; dx < scale; dx++ {
						x, y := left+col*scale+dx, top+row*scale+dy
						if x >= 0 && x < width && y >= 0 && y < height {
							img.Set(x, y, c)
						}
					}
				}
			}
		}
		left += 5*scale + 8 + randomInt(3)
	}
	// 噪点：60 个。
	for i := 0; i < 60; i++ {
		img.Set(randomInt(width), randomInt(height), randomColor(120, 200))
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, fmt.Errorf("encode captcha png: %w", err)
	}
	return buf.Bytes(), nil
}

func drawLine(img *image.RGBA, x0, y0, x1, y1 int, c color.RGBA) {
	dx, dy := x1-x0, y1-y0
	steps := dx
	if dy > steps || -dy > steps {
		steps = dy
	}
	if steps < 0 {
		steps = -steps
	}
	if steps == 0 {
		img.Set(x0, y0, c)
		return
	}
	for i := 0; i <= steps; i++ {
		x := x0 + dx*i/steps
		y := y0 + dy*i/steps
		img.Set(x, y, c)
	}
}

func randomInt(max int) int {
	if max <= 0 {
		return 0
	}
	v, err := rand.Int(rand.Reader, big.NewInt(int64(max)))
	if err != nil {
		return 0
	}
	return int(v.Int64())
}

func randomColor(min, max int) color.RGBA {
	span := max - min
	if span <= 0 {
		span = 1
	}
	return color.RGBA{
		R: uint8(min + randomInt(span)),
		G: uint8(min + randomInt(span)),
		B: uint8(min + randomInt(span)),
		A: 0xFF,
	}
}
