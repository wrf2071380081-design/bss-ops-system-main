package testplatform

import (
	"context"
	"errors"
	"fmt"
)

// ErrReportUnavailable 表示平台这条任务没有可下载的压测报告（或平台不可达）。
//
// 特意不复用 domain/testplatform 的错误：报告下载是 BSS 侧的旁路能力，
// 调用方只需要区分「能拿到」和「拿不到」，不需要知道平台内部状态。
var ErrReportUnavailable = errors.New("performance report unavailable")

// ErrReportMissing 表示平台明确回了 404：这条任务没有压测报告。
// 与「平台不可达」区分开，前者是业务事实（连通性测试本来就没有压测报告），
// 后者是环境问题，给用户的下一步动作完全不同。
var ErrReportMissing = errors.New("performance report not found")

// reportFormatXLSX 是平台「压测报告」按钮对应的导出格式。
//
// 2026-12-04 在同一任务上实测（j_20261204_101427_e5fde6）：
//   format=xlsx               → report.xlsx，12.9KB，**原始数据表**
//   format=performance-report → performance-report.xlsx，26.3KB，**压测报告**
// 其它取值（report/performance/summary/excel…）都回落到 JSON 全量（590KB+）。
// 之前这里填的是 xlsx，所以用户下载到的其实是「Excel 数据表」而非压测报告。
// 只认这一个值，不做降级——降级会把原始数据表冒充成压测报告。
const reportFormatXLSX = "performance-report"

// FetchPerformanceReport 按平台任务号取压测报告原件。
func (g *Gateway) FetchPerformanceReport(ctx context.Context, jobID string) ([]byte, error) {
	if g == nil || g.client == nil {
		return nil, ErrReportUnavailable
	}
	raw, status, err := g.client.Report(ctx, jobID, reportFormatXLSX)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrReportUnavailable, err)
	}
	// 404 = 平台没有这条任务的压测报告（连通性测试不产出），属业务事实。
	if status == 404 {
		return nil, fmt.Errorf("%w: job=%s", ErrReportMissing, jobID)
	}
	if status < 200 || status > 299 || len(raw) == 0 {
		return nil, fmt.Errorf("%w: status %d", ErrReportUnavailable, status)
	}
	return raw, nil
}
