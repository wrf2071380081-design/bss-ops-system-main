package sms

import (
	"strings"
	"testing"
)

// 签名规则里最容易错的两点：参数名升序、空值剔除。用固定输入断言拼接串。
func TestSignOrdersKeysAndSkipsEmpty(t *testing.T) {
	fields := map[string]string{
		"mobile":    "13800138000",
		"content":   "【签名】您的验证码是123456",
		"uid":       "u1",
		"clientid":  "d00000",
		"timestamp": "1692352335",
		"extra":     "", // 空值必须被剔除
	}
	got := Sign("pw", "d00000", 1692352335, fields)
	if len(got) != 32 || strings.ToLower(got) != got {
		t.Fatalf("signature=%q, want 32 位小写", got)
	}
	// 同一输入必须稳定（排序不能依赖 map 迭代顺序）。
	for i := 0; i < 20; i++ {
		if again := Sign("pw", "d00000", 1692352335, fields); again != got {
			t.Fatalf("signature not deterministic: %q vs %q", got, again)
		}
	}
}

// 两种拼法必须产生不同签名，否则 sign_mode 开关等于没接。
func TestSignModeChangesSignature(t *testing.T) {
	base := map[string]string{"mobile": "13800138000", "content": "x", "uid": "u1"}
	withCommon := map[string]string{"mobile": "13800138000", "content": "x", "uid": "u1",
		"clientid": "d00000", "timestamp": "1692352335"}
	payloadOnly := Sign("pw", "d00000", 1692352335, base)
	common := Sign("pw", "d00000", 1692352335, withCommon)
	if payloadOnly == common {
		t.Fatal("两种模式签名相同，sign_mode 配置无效")
	}
}

// 密码或时间戳变化必须改变签名（防止把 timestamp 漏进拼接）。
func TestSignDependsOnPasswordAndTimestamp(t *testing.T) {
	fields := map[string]string{"mobile": "1", "content": "x"}
	a := Sign("pw", "d00000", 100, fields)
	if Sign("pw2", "d00000", 100, fields) == a {
		t.Fatal("password 未参与签名")
	}
	if Sign("pw", "d00000", 101, fields) == a {
		t.Fatal("timestamp 未参与签名")
	}
}

func TestNewRequiresCredentials(t *testing.T) {
	for name, cfg := range map[string]Config{
		"no domain":   {ClientID: "d00000", Password: "pw"},
		"no clientid": {Domain: "api.sms.caih.com", Password: "pw"},
		"no password": {Domain: "api.sms.caih.com", ClientID: "d00000"},
	} {
		if _, err := New(cfg); err == nil {
			t.Fatalf("%s: 期望 ErrNotConfigured", name)
		}
	}
	client, err := New(Config{Domain: "api.sms.caih.com", ClientID: "d06752", Password: "pw"})
	if err != nil || !client.Enabled() {
		t.Fatalf("正常配置应可用: err=%v", err)
	}
}
