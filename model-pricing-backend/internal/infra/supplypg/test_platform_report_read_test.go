package supplypg

import (
	"database/sql"
	"strings"
	"testing"
)

// 压测结论（2026-12-09）：通过与否只认平台 pressure_passed；文案必须写清指标全名。
func TestBuildStressConclusion(t *testing.T) {
	base := reportRow{jobID: "31", category: "stress", status: "SUCCEEDED"}

	// 未通过 + 有有效成功率与样本数：人话里要带指标名、实际值、阈值与分子分母。
	failed := base
	failed.pressureGate = sqlNullString("false")
	failed.availability = sqlNullString("0.0900")
	failed.sampleCount = sqlNullInt(91)
	got := buildStressConclusion(failed, 0.995)
	if got == nil || got.Passed {
		t.Fatalf("应判定未通过：%+v", got)
	}
	want := "有效成功率 9.0%，低于要求 99.5%（成功 8 / 总计 91）"
	if got.Message != want {
		t.Fatalf("文案不合口径：got %q want %q", got.Message, want)
	}

	// 未通过但平台没回有效成功率：不编数字。
	noRate := base
	noRate.pressureGate = sqlNullString("false")
	if msg := buildStressConclusion(noRate, 0.995).Message; strings.Contains(msg, "%") {
		t.Fatalf("没有比率时不该出现百分比：%q", msg)
	}

	// 通过：直接用平台结论，不改写。
	passed := base
	passed.pressureGate = sqlNullString("true")
	if got := buildStressConclusion(passed, 0.995); got == nil || !got.Passed || got.Message != "压测通过" {
		t.Fatalf("通过时结论不对：%+v", got)
	}

	// 平台与 test_report 都没给：不造结论。
	if got := buildStressConclusion(base, 0.995); got != nil {
		t.Fatalf("没有判定依据时不该造结论：%+v", got)
	}

	// 阈值从参数来（配置项），不是写死 99.5。
	if got := buildStressConclusion(failed, 0.99); got.ThresholdPercent != "99" {
		t.Fatalf("阈值应来自参数：%+v", got)
	}
}

func sqlNullString(v string) sql.NullString { return sql.NullString{String: v, Valid: true} }
func sqlNullInt(v int64) sql.NullInt64      { return sql.NullInt64{Int64: v, Valid: true} }
