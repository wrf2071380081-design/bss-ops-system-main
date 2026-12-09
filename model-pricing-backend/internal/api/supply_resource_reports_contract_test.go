package api

import (
	"testing"
	"time"

	"model_bss/internal/domain/supply"
)

// 报告详情契约（2026-12-09）：Files[].Name 必须是**纯文件名**，不能带目录。
//
// 这条校验是防目录穿越的硬约束，但它曾经把 COS 的 key（stress-reports/1/12/12.json）
// 当成 Name 拒掉，导致「测试与报告」整页 409。修法是把"展示名"和"存储位置"拆成
// Name（对外，纯文件名）与 Key（内部，json:"-"），这里锁住这个边界。
func TestValidResourceReportDetailNameHasNoPath(t *testing.T) {
	base := supply.ResourceReportDetail{
		ResourceReportView: supply.ResourceReportView{
			ID: "12", ResourceID: "10", TestJobID: "12", TestReportID: "34",
			Status: "COMPLETED", TestItem: "stress", CreatedAt: time.Now().Add(-time.Hour),
			TestedAt: ptrAt(time.Now().Add(-30 * time.Minute)), FinishedAt: ptrAt(time.Now()),
			TargetMatches: ptrBool2(true), Source: "INTERNAL",
			CacheStats: supply.ResourceCacheStats{ReportID: "12", Status: "NOT_TESTED"},
		},
		Files: []supply.ResourceReportFile{{ID: "34", Name: "12.json", Key: "stress-reports/10/12/12.json", CanDownload: true}},
	}
	if !validResourceReportDetail(&base, "10", "12") {
		t.Fatal("Name 是纯文件名 + Key 带目录 应通过")
	}

	// Name 里塞目录：必须被拒（防穿越）。
	bad := base
	bad.Files = []supply.ResourceReportFile{{ID: "34", Name: "stress-reports/10/12/12.json", CanDownload: true}}
	if validResourceReportDetail(&bad, "10", "12") {
		t.Fatal("Name 含 '/' 必须被拒")
	}
}

func ptrAt(v time.Time) *time.Time { return &v }
func ptrBool2(v bool) *bool        { return &v }
