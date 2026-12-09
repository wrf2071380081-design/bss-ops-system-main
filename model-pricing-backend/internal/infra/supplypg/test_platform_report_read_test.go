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

	// 通过：2026-12-09 起按**有效成功率**判定，不再看平台 pressure_passed。
	passed := base
	passed.pressureGate = sqlNullString("false")
	passed.availability = sqlNullString("1.0000")
	passed.sampleCount = sqlNullInt(100)
	got = buildStressConclusion(passed, 0.995)
	if got == nil || !got.Passed {
		t.Fatalf("成功率 100%% 应判通过（即使平台判否）：%+v", got)
	}
	if !strings.Contains(got.Message, "100.0%") {
		t.Fatalf("通过文案要带出成功率：%q", got.Message)
	}
	if got.PlatformNote == "" {
		t.Fatal("平台判否而本地判通过时，必须给差异说明")
	}

	// 没有任何成功率：判不了 → 待确认（不能当通过，也不能说未通过）。
	if got := buildStressConclusion(base, 0.995); got == nil || !got.Pending || got.Passed {
		t.Fatalf("没有成功率时应待确认：%+v", got)
	}

	// 阈值从参数来（配置项），不是写死 99.5。
	if got := buildStressConclusion(failed, 0.99); got.ThresholdPercent != "99" {
		t.Fatalf("阈值应来自参数：%+v", got)
	}
}

func sqlNullString(v string) sql.NullString { return sql.NullString{String: v, Valid: true} }
func sqlNullInt(v int64) sql.NullInt64      { return sql.NullInt64{Int64: v, Valid: true} }

// 缺成功率时必须给「待确认」，不能武断说「未通过」（2026-12-09 用户口径）。
// 平台可能实际是 100%，只是没回成功率（资源 #190 实测）。
func TestBuildStressConclusionPendingWhenNoRate(t *testing.T) {
	row := reportRow{jobID: "31", category: "stress", status: "SUCCEEDED"}
	row.pressureGate = sqlNullString("false")
	row.rps = sqlNullString("6.72")
	row.ratio = sqlNullString("99.94")
	row.ratioAvail = sql.NullBool{Bool: true, Valid: true}

	got := buildStressConclusion(row, 0.995)
	if got == nil || !got.Pending || got.Passed {
		t.Fatalf("缺成功率应判待确认：%+v", got)
	}
	if strings.Contains(got.Message, "未通过") {
		t.Fatalf("待确认文案里不能出现「未通过」：%q", got.Message)
	}
	if !strings.Contains(got.Message, "RPS 6.72") || !strings.Contains(got.Message, "缓存命中率 99.94%") {
		t.Fatalf("应带出手头其他指标：%q", got.Message)
	}
}

// 成功率达标但平台判未通过：矛盾，标待确认并写出成功率（验证 #2 要求"必须带出 100%"）。
func TestBuildStressConclusionRateAboveThresholdButPlatformFailed(t *testing.T) {
	row := reportRow{jobID: "31", category: "stress", status: "SUCCEEDED"}
	row.pressureGate = sqlNullString("false")
	row.availability = sqlNullString("1.0000")
	row.sampleCount = sqlNullInt(100)

	got := buildStressConclusion(row, 0.995)
	if got == nil || !got.Passed || got.Pending {
		t.Fatalf("成功率达标应判通过：%+v", got)
	}
	if !strings.Contains(got.Message, "100.0%") {
		t.Fatalf("必须带出 100%%：%q", got.Message)
	}
	if !strings.Contains(got.PlatformNote, "平台综合判定未通过") {
		t.Fatalf("应说明与平台结论的差异：%q", got.PlatformNote)
	}
	if got.PlatformPassed == nil || *got.PlatformPassed {
		t.Fatalf("平台判定要原样带出来作参考：%+v", got.PlatformPassed)
	}
}
