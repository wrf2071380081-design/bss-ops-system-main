package supply

// PerformanceReport 是平台出具的「压测报告」原件（xlsx）。
//
// 2026-12-03：报告不再以本地 JSON 摘要交付。压测报告由 llm-inspector 按
// /test-jobs/{job_id}/report?format=xlsx 生成，可读性远高于我们自己的 JSON 摘要，
// 内部与供应商两侧都直接取这一份原件。
//
// 取值走「实时拉取」：报告正文不进我们的库、不落盘，避免平台清理任务后
// 我们留下无法对账的旧副本；平台始终是唯一权威。
type PerformanceReport struct {
	// Name 是对外下载名，与平台导出的文件名一致：<external_job_id>_performance-report.xlsx
	Name string
	// ContentType 固定为 xlsx 的 MIME，由服务端按内容校验后给出。
	ContentType string
	// Content 是报告原件字节。
	Content []byte
}
