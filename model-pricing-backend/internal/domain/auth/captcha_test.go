package auth

import (
	"bytes"
	"encoding/base64"
	"image/png"
	"strings"
	"testing"
	"time"

	"model_bss/pkg/cache"
)

// 图形验证码（2026-12-09）：一次性消费 + 大小写不敏感 + 过期即失效。
func TestCaptchaIssueAndVerify(t *testing.T) {
	svc := NewCaptchaService(cache.New())
	answer, err := svc.Issue()
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	if answer.ID == "" || !strings.HasPrefix(answer.Image, "data:image/png;base64,") {
		t.Fatalf("签发的图形码不完整：%+v", answer)
	}
	// 答案在服务端缓存里（小写），这里直接读出来验证语义：验证时大小写不敏感。
	raw, ok := svc.kv.Get(captchaKeyPrefix + answer.ID)
	if !ok || len(raw) != captchaLength {
		t.Fatalf("缓存里应存 4 位答案，got %q ok=%v", raw, ok)
	}
	if !svc.Verify(answer.ID, strings.ToUpper(string(raw))) {
		t.Fatal("大写输入也应通过（不区分大小写）")
	}
}

func TestCaptchaOneTimeConsumption(t *testing.T) {
	svc := NewCaptchaService(cache.New())
	answer, _ := svc.Issue()
	raw, _ := svc.kv.Get(captchaKeyPrefix + answer.ID)
	if !svc.Verify(answer.ID, string(raw)) {
		t.Fatal("第一次应通过")
	}
	if svc.Verify(answer.ID, string(raw)) {
		t.Fatal("第二次必须失败（一次性消费）")
	}
}

func TestCaptchaWrongCodeConsumes(t *testing.T) {
	svc := NewCaptchaService(cache.New())
	answer, _ := svc.Issue()
	raw, _ := svc.kv.Get(captchaKeyPrefix + answer.ID)
	if svc.Verify(answer.ID, "zzzz") {
		t.Fatal("错误答案不该通过")
	}
	// 错也作废：否则可以对同一张图暴力枚举。
	if svc.Verify(answer.ID, string(raw)) {
		t.Fatal("答错后这张图就该作废")
	}
}

func TestCaptchaExpired(t *testing.T) {
	kv := cache.New()
	svc := NewCaptchaService(kv)
	answer, _ := svc.Issue()
	raw, _ := kv.Get(captchaKeyPrefix + answer.ID)
	// 直接把 TTL 改短再等过期（进程内 cache 用真实时间）。
	kv.Set(captchaKeyPrefix+answer.ID, raw, 1*time.Millisecond)
	time.Sleep(5 * time.Millisecond)
	if svc.Verify(answer.ID, string(raw)) {
		t.Fatal("过期后必须失败")
	}
}

func TestCaptchaUnavailableWithoutCache(t *testing.T) {
	svc := NewCaptchaService(nil)
	if _, err := svc.Issue(); err == nil {
		t.Fatal("没有 cache 时必须报错，不能静默发码")
	}
	if svc.Verify("id", "code") {
		t.Fatal("没有 cache 时校验必须失败")
	}
}

// 图得真的是图：能被 png 解码、尺寸 120×40、而且有墨（不是一张空白图）。
func TestCaptchaImageIsDrawable(t *testing.T) {
	svc := NewCaptchaService(cache.New())
	answer, err := svc.Issue()
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	raw := strings.TrimPrefix(answer.Image, "data:image/png;base64,")
	blob, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		t.Fatalf("图片不是合法 base64：%v", err)
	}
	img, err := png.Decode(bytes.NewReader(blob))
	if err != nil {
		t.Fatalf("图片不是合法 png：%v", err)
	}
	if b := img.Bounds(); b.Dx() != 120 || b.Dy() != 40 {
		t.Fatalf("尺寸应为 120x40，got %dx%d", b.Dx(), b.Dy())
	}
	ink := 0
	for y := 0; y < 40; y++ {
		for x := 0; x < 120; x++ {
			r, g, b, _ := img.At(x, y).RGBA()
			if r < 0xF000 || g < 0xF000 || b < 0xF000 {
				ink++
			}
		}
	}
	if ink < 200 {
		t.Fatalf("图上几乎没有内容（非白像素 %d），绘制逻辑可能没生效", ink)
	}
}
