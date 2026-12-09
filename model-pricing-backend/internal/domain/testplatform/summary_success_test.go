package testplatform

import (
	"encoding/json"
	"testing"
)

// 成功率解析（2026-12-09）：平台报告带 ok / errors / requests 三列，
// 落库要的是 0..1 的 availability + 总请求数 + 失败数。
//
// 两份真实报告的形态（用户提供）：
//
//	压测报告_13.xlsx：成功率 100%，成功 100，失败 0
//	压测报告_10.xlsx：成功率 13%， 成功 13， 失败 87
func TestStressSuccessFromCounts(t *testing.T) {
	cases := []struct {
		name       string
		tier       string
		wantRate   string
		wantTotal  int64
		wantFailed int64
	}{
		{"全部成功", `{"requests":100,"ok":100,"errors":0}`, "1.0000", 100, 0},
		{"13% 成功", `{"requests":100,"ok":13,"errors":87}`, "0.1300", 100, 87},
	}
	for _, c := range cases {
		var tier map[string]any
		if err := json.Unmarshal([]byte(c.tier), &tier); err != nil {
			t.Fatal(err)
		}
		rate, total, failed := stressSuccess(tier, nil, nil, nil)
		if rate == nil || *rate != c.wantRate {
			t.Fatalf("%s: availability=%v want %s", c.name, rate, c.wantRate)
		}
		if total == nil || *total != c.wantTotal {
			t.Fatalf("%s: sample=%v want %d", c.name, total, c.wantTotal)
		}
		if failed == nil || *failed != c.wantFailed {
			t.Fatalf("%s: failed=%v want %d", c.name, failed, c.wantFailed)
		}
	}
}

// 没有 requests 时用 ok+errors 求和；只有百分数时除以 100。
func TestStressSuccessFallbacks(t *testing.T) {
	var counts map[string]any
	_ = json.Unmarshal([]byte(`{"ok":9,"errors":91}`), &counts)
	rate, total, failed := stressSuccess(counts, nil, nil, nil)
	if rate == nil || *rate != "0.0900" || total == nil || *total != 100 || failed == nil || *failed != 91 {
		t.Fatalf("ok+errors 求和失败：%v %v %v", rate, total, failed)
	}

	// 平台只给百分数：必须除以 100（存成 13 会被界面算成 1300%）。
	var pct map[string]any
	_ = json.Unmarshal([]byte(`{"success_rate":13}`), &pct)
	rate, _, _ = stressSuccess(pct, nil, nil, nil)
	if rate == nil || *rate != "0.1300" {
		t.Fatalf("百分数应除以 100：%v", rate)
	}

	// 老报告没有这些列 → 全 nil（界面显示「—」，不报错）。
	var empty map[string]any
	_ = json.Unmarshal([]byte(`{"qps":6.72,"tps":41414.88}`), &empty)
	rate, total, failed = stressSuccess(empty, nil, nil, nil)
	if rate != nil || total != nil || failed != nil {
		t.Fatalf("缺列时应全为 nil：%v %v %v", rate, total, failed)
	}
}

// 真机报告的 errors 是**数组**（失败明细，空数组表示没有失败），别当成数字。
func TestStressSuccessErrorsAsArray(t *testing.T) {
	var tier map[string]any
	if err := json.Unmarshal([]byte(`{"requests":1117,"ok":1117,"errors":[]}`), &tier); err != nil {
		t.Fatal(err)
	}
	rate, total, failed := stressSuccess(tier, nil, nil, nil)
	if rate == nil || *rate != "1.0000" || total == nil || *total != 1117 || failed == nil || *failed != 0 {
		t.Fatalf("空错误数组应算 0 个失败：%v %v %v", rate, total, failed)
	}

	// 有明细时按长度算失败数（3 条 → 失败 3 / 总 10 → 0.7）。
	var withItems map[string]any
	_ = json.Unmarshal([]byte(`{"requests":10,"ok":7,"errors":[{"code":1},{"code":2},{"code":3}]}`), &withItems)
	rate, _, failed = stressSuccess(withItems, nil, nil, nil)
	if rate == nil || *rate != "0.7000" || failed == nil || *failed != 3 {
		t.Fatalf("错误明细数组长度应作为失败数：%v %v", rate, failed)
	}
}

// 真机 8.json 的形态：ok=13 / requests=100 / errors=[]（空数组不代表没失败）。
// 失败数必须按 总数-成功 算，否则 error_rate 会被算成 0。
func TestStressSuccessFailedCountIsArithmetic(t *testing.T) {
	var tier map[string]any
	if err := json.Unmarshal([]byte(`{"requests":100,"ok":13,"errors":[]}`), &tier); err != nil {
		t.Fatal(err)
	}
	rate, total, failed := stressSuccess(tier, nil, nil, nil)
	if rate == nil || *rate != "0.1300" || total == nil || *total != 100 {
		t.Fatalf("解析不对：%v %v", rate, total)
	}
	if failed == nil || *failed != 87 {
		t.Fatalf("失败数应为 87（100-13），got %v", failed)
	}
}
