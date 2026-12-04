package api

import (
	"context"
	"errors"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"model_bss/internal/domain/supply"
	"model_bss/pkg/apperr"
	"model_bss/pkg/response"
)

// PerformanceReportReader 是「压测报告原件」的读取端口。
//
// 两侧权限不同，故拆成两个方法：内部按资源归属、供应商按申报行归属。
// 实现必须是**实时向平台取**，不得返回我们自己的 JSON 摘要——
// 2026-12-03 业务要求：对外只交付平台出具的 performance-report.xlsx。
type PerformanceReportReader interface {
	ForInternal(ctx context.Context, actorID, resourceID, reportID string) (*supply.PerformanceReport, error)
	ForSupplier(ctx context.Context, supplierID, submissionID, reportID string) (*supply.PerformanceReport, error)
	// ExternalJobID 把我们的报告号翻译成平台任务号（内部侧拼跳转链接用）。
	ExternalJobID(ctx context.Context, actorID, resourceID, reportID string) (string, error)
}

type performanceReportHandler struct {
	reader PerformanceReportReader
	// platformBaseURL 是 llm-inspector 的对外地址，用于拼「查看平台任务」链接。
	platformBaseURL string
}

// download 内部侧下载压测报告。
//
// GET /api/internal/resources/:id/test-reports/:reportId/performance-report
func (h *performanceReportHandler) download(c *gin.Context) {
	if h == nil || h.reader == nil {
		supplyHTTPError(c, supply.ErrDependencyUnavailable)
		return
	}
	resourceID, reportID, actorID, ok := reportRequestIdentity(c)
	if !ok {
		return
	}
	report, err := h.reader.ForInternal(c.Request.Context(), actorID, resourceID, reportID)
	if err != nil {
		writePerformanceReportError(c, err)
		return
	}
	writePerformanceReport(c, report)
}

// performanceReportLinkHandler 返回该报告对应的平台任务详情地址（内部侧展示用）。
//
// 平台任务号（j_...）存在 test_job.external_job_id，是唯一的跨系统锚点；
// 我们的报告号是自增整数，跟平台对不上，所以必须由后端翻译后再给前端。
type performanceReportLinkHandler struct {
	linker          PerformanceReportLinker
	platformBaseURL string
}

// PerformanceReportLinker 只负责「我们的报告 → 平台任务号」，不取文件。
type PerformanceReportLinker interface {
	ExternalJobID(ctx context.Context, actorID, resourceID, reportID string) (string, error)
}

// link 内部侧取平台任务跳转地址。
//
// GET /api/internal/resources/:id/test-reports/:reportId/platform-link
func (h *performanceReportLinkHandler) link(c *gin.Context) {
	if h == nil || h.linker == nil {
		supplyHTTPError(c, supply.ErrDependencyUnavailable)
		return
	}
	resourceID, reportID, actorID, ok := reportRequestIdentity(c)
	if !ok {
		return
	}
	jobID, err := h.linker.ExternalJobID(c.Request.Context(), actorID, resourceID, reportID)
	if err != nil {
		writePerformanceReportError(c, err)
		return
	}
	// 平台详情页路由是 /jobs/{job_id}（实测 j_20261204_101427_e5fde6：
	// http://10.19.218.33:18080/jobs/j_20261204_101427_e5fde6）。
	// 之前拼的是 /test-jobs/（那是 API 路径），所以点进去只能落到平台首页。
	url := strings.TrimRight(h.platformBaseURL, "/") + "/jobs/" + jobID
	response := gin.H{"external_job_id": jobID, "url": url}
	c.JSON(http.StatusOK, gin.H{"code": 0, "message": "ok", "data": response})
}

// supplierPerformanceReportHandler 供应商侧下载压测报告。
//
// 供应商没有平台凭据，出站由我们代理；这里只做身份与归属校验。
type supplierPerformanceReportHandler struct {
	reader     PerformanceReportReader
	supplierID func(*gin.Context) (int64, bool)
}

// download 供应商下载自己申报行所属任务的压测报告。
//
// GET /api/supplier/submissions/:id/reports/:reportId/performance-report
func (h *supplierPerformanceReportHandler) download(c *gin.Context) {
	if h == nil || h.reader == nil || h.supplierID == nil {
		supplyHTTPError(c, supply.ErrDependencyUnavailable)
		return
	}
	submissionID, reportID := c.Param("id"), c.Param("reportId")
	if _, err := planPositiveID(submissionID); err != nil {
		supplyHTTPError(c, err)
		return
	}
	if _, err := planPositiveID(reportID); err != nil {
		supplyHTTPError(c, err)
		return
	}
	supplierID, ok := h.supplierID(c)
	if !ok {
		return
	}
	report, err := h.reader.ForSupplier(c.Request.Context(), strconv.FormatInt(supplierID, 10), submissionID, reportID)
	if err != nil {
		writePerformanceReportError(c, err)
		return
	}
	writePerformanceReport(c, report)
}

// writePerformanceReportError 把报告获取失败翻译成可执行提示。
//
// 通用 supplyHTTPError 会把「平台不可达」「该任务没有报告」都压成 503/500，
// 前端再统一显示「服务暂时不可用」——用户既不知道是内网问题还是本来就没有报告。
func writePerformanceReportError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, supply.ErrNotFound):
		response.Error(c, apperr.New(apperr.ErrNotFound.Code,
			"该测试任务没有压测报告：只有压力测试会产出，连通性测试不产出", 404))
	case errors.Is(err, supply.ErrDependencyUnavailable):
		response.Error(c, apperr.New(apperr.ErrSystem.Code,
			"连不上测试平台，请确认已连接公司内网后重试", 503))
	case errors.Is(err, supply.ErrReadContract):
		response.Error(c, apperr.New(apperr.ErrSystem.Code,
			"测试平台返回的不是有效的压测报告，请稍后重试", 502))
	case errors.Is(err, supply.ErrForbidden):
		response.Error(c, apperr.ErrForbidden)
	default:
		response.Error(c, apperr.New(apperr.ErrSystem.Code,
			"压测报告获取失败，请稍后重试", 502))
	}
}

// writePerformanceReport 统一出口：只写文件流，不走统一响应信封。
func writePerformanceReport(c *gin.Context, report *supply.PerformanceReport) {
	if report == nil || len(report.Content) == 0 || strings.TrimSpace(report.Name) == "" || strings.ContainsAny(report.Name, `/\\`) {
		supplyHTTPError(c, supply.ErrReadContract)
		return
	}
	contentType := report.ContentType
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	disposition := mime.FormatMediaType("attachment", map[string]string{"filename": report.Name})
	if disposition == "" {
		supplyHTTPError(c, supply.ErrReadContract)
		return
	}
	c.Header("Content-Disposition", disposition)
	c.Header("Cache-Control", "private, no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(http.StatusOK, contentType, report.Content)
}
