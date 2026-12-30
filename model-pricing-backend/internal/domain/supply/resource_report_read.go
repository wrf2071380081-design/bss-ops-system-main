package supply

import (
	"io"
	"time"

	"model_bss/internal/domain/testplatform"
)

// ResourceReportView is the safe read projection consumed by the A model-plaza
// report panel. The provider owns report provenance and target matching.
type ResourceReportView struct {
	ID string `json:"id"`
	// B history is job-based; the persisted evidence report has its own ID.
	TestJobID          string                `json:"test_job_id,omitempty"`
	TestReportID       string                `json:"test_report_id,omitempty"`
	Verdict            string                `json:"verdict,omitempty"`
	ResourceID         string                `json:"resource_id"`
	Status             string                `json:"status"`
	CreatedAt          time.Time             `json:"created_at"`
	TestedAt           *time.Time            `json:"tested_at"`
	TestItem           string                `json:"test_item"`
	OperatorName       string                `json:"operator_name"`
	Source             string                `json:"source"`
	AccessLineName     string                `json:"access_line_name,omitempty"`
	AccessLineSetup    bool                  `json:"access_line_setup,omitempty"`
	Scene              string                `json:"scene"`
	FinishedAt         *time.Time            `json:"finished_at"`
	TargetMatches      *bool                 `json:"target_matches"`
	ConnectivityPassed *bool                 `json:"connectivity_passed"`
	PressurePassed     *bool                 `json:"pressure_passed"`
	Metrics            ResourceReportMetrics `json:"metrics"`
	CacheStats         ResourceCacheStats    `json:"cache_stats"`
	// Stress 是压测结论（只对 test_item=stress 的报告有值）。
	// 结论一律取平台回传的 pressure_passed，**不在本地重算阈值**；
	// 这里只负责把"差在哪"翻译成人话，避免界面只给一串数字。
	Stress *StressConclusion `json:"stress,omitempty"`
	// DataComplete=false 表示平台承认本次数据不完整（指标可能缺失）。
	DataComplete *bool `json:"data_complete,omitempty"`
	// TargetRPS / SteadyRPS 是压测的目标 RPS 与稳态 RPS，**只做展示**（不参与判定）。
	// 平台报告没给就是 nil —— 界面只显示实际值，不编造目标。
	TargetRPS *string `json:"target_rps,omitempty"`
	SteadyRPS *string `json:"steady_rps,omitempty"`
}

// StressConclusion 是压测结论的展示口径。
//
// Message 里出现的任何「X% 低于 Y%」都必须写清指标全名——
// 只写「9% < 99.5%」等于没说（2026-12-09 用户明确要求）。
type StressConclusion struct {
	Passed bool `json:"passed"`
	// Pending 表示"判不了"：平台没回有效成功率（或与平台判定矛盾），
	// 这时候界面必须写「⚠️ 待确认」而不是「❌ 未通过」——说未通过是武断的。
	Pending bool `json:"pending,omitempty"`
	// Message 形如：「有效成功率 9.0%，低于要求 99.5%（成功 9 / 总计 91）」
	Message string `json:"message"`
	// PlatformPassed 是平台自己的综合判定（pressure_passed），**只作参考、不参与判定**。
	// 平台把它和 RPS 目标混在一起算，我们只认有效成功率（2026-12-09 产品口径）。
	PlatformPassed *bool `json:"platform_passed,omitempty"`
	// PlatformNote 是"两边判定不一致"时的灰字说明，例如：
	// 「平台综合判定未通过（可能因 RPS 未达目标 10，实际 6.72）；本平台按有效成功率判定」
	PlatformNote string `json:"platform_note,omitempty"`
	// AvailabilityPercent 是有效成功率（百分比，一位小数，如 "9.0"）。
	AvailabilityPercent string `json:"availability_percent,omitempty"`
	// ThresholdPercent 是要求值（如 "99.5"），来自配置 stress_min_success_rate。
	ThresholdPercent string `json:"threshold_percent,omitempty"`
	SuccessCount     *int   `json:"success_count,omitempty"`
	SampleCount      *int   `json:"sample_count,omitempty"`
}

type ResourceReportPage struct {
	List  []ResourceReportView `json:"list"`
	Total int64                `json:"total"`
	Page  int                  `json:"page"`
	Size  int                  `json:"size"`
}

type ResourceReportFile struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Key 是文件在存储里的真实位置（COS 对象 key，如 stress-reports/1/12/12.json）。
	//
	// 为什么单独一个字段：对外契约（validResourceReportDetail）要求 Name 是**纯文件名**
	// （不能含 "/"，那是防目录穿越的硬约束），而 COS 的 key 天生带层级目录。
	// 把两者混成一个字段，要么契约 409、要么下载拿不到对象——2026-12-09 的
	// 「测试与报告 409」就是这么来的。json:"-" 保证它不进接口。
	Key               string `json:"-"`
	CanDownload       bool   `json:"can_download"`
	UnavailableReason string `json:"unavailable_reason,omitempty"`
}

type ResourceReportDetail struct {
	ResourceReportView
	Files       []ResourceReportFile            `json:"files"`
	Diagnostics *testplatform.ReportDiagnostics `json:"diagnostics,omitempty"`
}

// ResourceReportFileContent is returned by the trusted attachment provider;
// storage paths and object-store URLs never enter the HTTP response.
type ResourceReportFileContent struct {
	Name        string
	ContentType string
	Size        int64
	Body        io.ReadCloser
}
