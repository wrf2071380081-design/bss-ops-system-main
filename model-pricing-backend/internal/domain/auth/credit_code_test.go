package auth

import "testing"

// 企业注册编号校验：国内 18 位（字符集校验）、海外不限长度、两者都选填。
func TestCreditCodeRules(t *testing.T) {
	cases := []struct {
		name  string
		code  string
		valid bool
	}{
		{"18 位数字+字母", "91110108MA01ABCD2X", true},
		{"17 位不够", "91110108MA01ABCD2", false},
		{"19 位太长", "91110108MA01ABCD2XY", false},
		{"含 I 不合法", "91110108MA01ABCD2I", false},
		{"含 O 不合法", "91110108MA01ABCD2O", false},
		{"含小写（归一化后合法）", "91110108ma01abcd2x", true},
		{"全数字 18 位", "123456789012345678", true},
	}
	for _, c := range cases {
		got := validUnifiedCreditCode(normalizeCreditCode(c.code))
		if got != c.valid {
			t.Fatalf("%s：got %v，want %v", c.name, got, c.valid)
		}
	}
}

func TestNormalizeCreditCode(t *testing.T) {
	if got := normalizeCreditCode("  9111 0108 ma01abcd2x "); got != "91110108MA01ABCD2X" {
		t.Fatalf("归一化结果不对：%q", got)
	}
}
