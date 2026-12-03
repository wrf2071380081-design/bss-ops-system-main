package auth

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"model_bss/pkg/cache"
)

type fakeSender struct {
	sid      string
	err      error
	calls    int
	lastBody string
}

func (f *fakeSender) Send(_ context.Context, _, content, _ string) (string, error) {
	f.calls++
	f.lastBody = content
	if f.err != nil {
		return "", f.err
	}
	return f.sid, nil
}

func (f *fakeSender) Enabled() bool { return true }

func testOTP(sender *fakeSender) *OTPService {
	kv := cache.New()
	return NewOTPService(sender, kv, OTPConfig{
		Mode:              "real",
		TTL:               5 * time.Minute,
		ResendInterval:    60 * time.Second,
		MobileHourlyLimit: 5,
		IPHourlyLimit:     20,
		ContentTemplate:   "【中国东信】您的BSS验证码为：{code}，5分钟内有效，请勿泄露与他人。",
	}, time.Now)
}

// 发码 → 从缓存拿码 → 校验通过 → 再校验失败（一次性消费）。
func TestOTPSendThenVerifyIsOneTime(t *testing.T) {
	sender := &fakeSender{sid: "sid-1"}
	svc := testOTP(sender)
	if _, err := svc.Send(context.Background(), "13800138000", OTPSceneLogin, "1.1.1.1"); err != nil {
		t.Fatalf("send: %v", err)
	}
	if sender.calls != 1 {
		t.Fatalf("sender calls=%d", sender.calls)
	}
	raw, ok := svc.cache.Get(otpCodeKey(OTPSceneLogin, "13800138000"))
	if !ok {
		t.Fatal("验证码未写入缓存")
	}
	var rec otpRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(rec.Code) != 6 {
		t.Fatalf("code=%q, want 6 位", rec.Code)
	}
	if err := svc.Verify(context.Background(), "13800138000", OTPSceneLogin, rec.Code); err != nil {
		t.Fatalf("首次校验应通过: %v", err)
	}
	if err := svc.Verify(context.Background(), "13800138000", OTPSceneLogin, rec.Code); !errors.Is(err, ErrCodeInvalid) {
		t.Fatalf("第二次校验应失败, got %v", err)
	}
}

// 同号 60 秒内不能重复发码。
func TestOTPSendCooldown(t *testing.T) {
	svc := testOTP(&fakeSender{sid: "s"})
	if _, err := svc.Send(context.Background(), "13800138001", OTPSceneLogin, ""); err != nil {
		t.Fatalf("first send: %v", err)
	}
	if _, err := svc.Send(context.Background(), "13800138001", OTPSceneLogin, ""); !errors.Is(err, ErrSMSTooFrequent) {
		t.Fatalf("second send 应被冷却拦截, got %v", err)
	}
}

// 输错 5 次后验证码作废，正确码也不再通过。
func TestOTPVerifyLocksAfterFiveFailures(t *testing.T) {
	svc := testOTP(&fakeSender{sid: "s"})
	if _, err := svc.Send(context.Background(), "13800138002", OTPSceneLogin, ""); err != nil {
		t.Fatal(err)
	}
	raw, _ := svc.cache.Get(otpCodeKey(OTPSceneLogin, "13800138002"))
	var rec otpRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < otpMaxTries; i++ {
		if err := svc.Verify(context.Background(), "13800138002", OTPSceneLogin, "000000"); !errors.Is(err, ErrCodeInvalid) {
			t.Fatalf("第 %d 次错码应失败, got %v", i+1, err)
		}
	}
	if err := svc.Verify(context.Background(), "13800138002", OTPSceneLogin, rec.Code); !errors.Is(err, ErrCodeInvalid) {
		t.Fatalf("作废后正确码也不应通过, got %v", err)
	}
}

// fixed 模式：不发短信，只认固定码。
func TestOTPFixedModeSkipsSMS(t *testing.T) {
	sender := &fakeSender{sid: "s"}
	svc := NewOTPService(sender, cache.New(), OTPConfig{Mode: "fixed", FixedCode: "1234"}, time.Now)
	if _, err := svc.Send(context.Background(), "13800138003", OTPSceneLogin, ""); err != nil {
		t.Fatalf("fixed send: %v", err)
	}
	if sender.calls != 0 {
		t.Fatalf("fixed 模式不应调用短信平台, calls=%d", sender.calls)
	}
	if err := svc.Verify(context.Background(), "13800138003", OTPSceneLogin, "1234"); err != nil {
		t.Fatalf("固定码应通过: %v", err)
	}
	if err := svc.Verify(context.Background(), "13800138003", OTPSceneLogin, "9999"); !errors.Is(err, ErrCodeInvalid) {
		t.Fatalf("错误固定码应失败, got %v", err)
	}
}

// 平台发送失败必须释放冷却，否则用户被卡 60 秒却什么都没收到。
func TestOTPSendFailureReleasesCooldown(t *testing.T) {
	sender := &fakeSender{err: errors.New("platform down")}
	svc := testOTP(sender)
	if _, err := svc.Send(context.Background(), "13800138004", OTPSceneLogin, ""); !errors.Is(err, ErrSMSUnavailable) {
		t.Fatalf("want ErrSMSUnavailable, got %v", err)
	}
	sender.err = nil
	if _, err := svc.Send(context.Background(), "13800138004", OTPSceneLogin, ""); err != nil {
		t.Fatalf("失败后应能立即重试, got %v", err)
	}
}

func TestOTPRejectsBadMobileAndScene(t *testing.T) {
	svc := testOTP(&fakeSender{sid: "s"})
	for _, mobile := range []string{"", "12345", "12800138000", "1380013800a"} {
		if _, err := svc.Send(context.Background(), mobile, OTPSceneLogin, ""); !errors.Is(err, ErrInvalidRegister) {
			t.Fatalf("mobile=%q 应被拒, got %v", mobile, err)
		}
	}
	if _, err := svc.Send(context.Background(), "13800138005", "other", ""); !errors.Is(err, ErrOTPSceneInvalid) {
		t.Fatalf("非法 scene 应被拒, got %v", err)
	}
}
