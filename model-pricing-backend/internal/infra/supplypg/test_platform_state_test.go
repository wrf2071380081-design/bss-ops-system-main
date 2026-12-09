package supplypg

import "testing"

// 状态推进判定（2026-12-09）：压测只看有效成功率，其它类别看 verdict。
func TestTestPassed(t *testing.T) {
	store := (&TestPlatformStore{}).WithStressMinSuccessRate(0.995)

	cases := []struct {
		name         string
		category     string
		verdict      string
		availability string
		want         bool
	}{
		// 压测：成功率达标即通过——即使平台 pressure_passed=false（资源 #190 的场景）。
		{"压测 100% 通过", "stress", "", "1.0000", true},
		{"压测 99.5% 刚好达标", "stress", "", "0.9950", true},
		{"压测 13% 不通过", "stress", "", "0.1300", false},
		{"压测没有成功率（NULL）", "stress", "", "", false},
		{"压测成功率非法", "stress", "", "abc", false},
		{"压测 verdict=pass 但没成功率", "stress", "pass", "", false}, // 没有依据不能当通过
		// 连通性等：仍按 verdict。
		{"连通性 pass", "protocolprobe", "pass", "", true},
		{"连通性 pass_with_warnings", "protocolprobe", "pass_with_warnings", "", true},
		{"连通性 fail", "protocolprobe", "fail", "", false},
		{"连通性 verdict 空", "protocolprobe", "", "", false},
	}
	for _, c := range cases {
		if got := store.testPassed(c.category, c.verdict, c.availability); got != c.want {
			t.Fatalf("%s：got %v want %v", c.name, got, c.want)
		}
	}

	// 阈值可配：改成 90% 后，13% 仍不过、95% 过。
	loose := (&TestPlatformStore{}).WithStressMinSuccessRate(0.9)
	if loose.testPassed("stress", "", "0.9500") != true {
		t.Fatal("阈值 90% 时 95% 应通过")
	}
	if loose.testPassed("stress", "", "0.1300") != false {
		t.Fatal("阈值 90% 时 13% 不应通过")
	}
}
