package supplypg

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"model_bss/internal/domain/supply"
)

// performanceReportJobID 只接受平台签发的任务号形态。
// 放宽到「j_ 开头、只含字母数字下划线」：平台已出现过多种后缀组合，
// 过严的正则会把真实任务误判成「没有报告」。
var performanceReportJobID = regexp.MustCompile(`^j_[0-9A-Za-z_]{8,64}$`)

// xlsxMagic 是 OOXML 工作簿的 zip 头。平台若返回 JSON 错误体或别的格式，
// 这里直接失败——宁可报错，也不能把一段 HTML/JSON 当成表格发给客户。
var xlsxMagic = []byte{'P', 'K', 0x03, 0x04}

// PerformanceReportFetcher 按平台任务号取压测报告原件。
type PerformanceReportFetcher interface {
	FetchPerformanceReport(ctx context.Context, externalJobID string) ([]byte, error)
}

// PerformanceReportService 把「我们的报告 ID」翻译成「平台任务号」并取原件。
//
// 两侧权限不同，因此拆成两个入口：
//   - ForInternal：内部员工，只要报告挂在目标资源上即可读。
//   - ForSupplier：供应商，报告必须挂在该供应商自己的申报行测试任务上。
//
// 两个入口都只接受 test_report.id，不接受调用方直接传平台任务号——
// 否则任何人可以拿任意 job_id 去拉别人的报告。
type PerformanceReportService struct {
	db      *sql.DB
	schema  string
	fetcher PerformanceReportFetcher
}

func NewPerformanceReportService(db *sql.DB, schema string, fetcher PerformanceReportFetcher) (*PerformanceReportService, error) {
	if db == nil || !modelSchemaName.MatchString(schema) {
		return nil, errors.New("performance report: invalid database or schema")
	}
	return &PerformanceReportService{db: db, schema: schema, fetcher: fetcher}, nil
}

func (s *PerformanceReportService) table(name string) string { return s.schema + "." + name }

// ForInternal 内部侧取报告：报告必须属于该资源。
func (s *PerformanceReportService) ForInternal(ctx context.Context, actorID, resourceID, reportID string) (*supply.PerformanceReport, error) {
	if s == nil || s.fetcher == nil {
		return nil, supply.ErrDependencyUnavailable
	}
	jobID, err := s.externalJobIDForInternal(ctx, actorID, resourceID, reportID)
	if err != nil {
		return nil, err
	}
	return s.fetch(ctx, jobID)
}

// ExternalJobID 只翻译不取文件，供内部侧拼「查看平台任务」链接。
func (s *PerformanceReportService) ExternalJobID(ctx context.Context, actorID, resourceID, reportID string) (string, error) {
	if s == nil {
		return "", supply.ErrDependencyUnavailable
	}
	return s.externalJobIDForInternal(ctx, actorID, resourceID, reportID)
}

func (s *PerformanceReportService) SubmissionExternalJobID(ctx context.Context, actorID, submissionID, rowID, jobID string) (string, error) {
	if s == nil {
		return "", supply.ErrDependencyUnavailable
	}
	if !modelIdentity(actorID) || !modelIdentity(submissionID) || !modelIdentity(rowID) || !modelIdentity(jobID) {
		return "", supply.ErrForbidden
	}
	const query = `
SELECT COALESCE(j.external_job_id, '')
FROM %s sub
JOIN %s sr ON sr.submission_id=sub.id AND sr.supplier_id=sub.supplier_id
JOIN %s j ON j.id=$3 AND (
    (j.id=sr.test_job_id AND j.category IN ('protocolprobe','baseline','comprehensive'))
    OR (j.id=sr.stress_job_id AND j.category='stress'))
JOIN %s res ON res.id=j.resource_id AND res.supplier_id=sub.supplier_id
    AND res.standard_model_id=sr.standard_model_id
WHERE sub.id=$1 AND sr.id=$2 AND sub.kind='MODEL_NEW'
  AND sub.submitted_at IS NOT NULL AND sub.status IN ('PENDING_APPROVAL','APPROVED','PROCESSING','COMPLETED','WITHDRAWN','REJECTED')
  AND (sr.resource_id IS NULL OR sr.resource_id=j.resource_id)`
	var externalID string
	err := s.db.QueryRowContext(ctx, fmt.Sprintf(query, s.table("submission"), s.table("submission_row_with_config"),
		s.table("test_job"), s.table("resource")), submissionID, rowID, jobID).Scan(&externalID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", supply.ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("lookup submission report job: %w", err)
	}
	return strings.TrimSpace(externalID), nil
}

// externalJobIDForInternal 内部侧的 reportID 是 **test_job.id**（不是 test_report.id）。
//
// 依据：报告读侧 DTO 的 ID/TestJobID 都取 job.id，test_report.id 另走 test_report_id 字段
// （test_platform_report_read.go buildReportView）。两侧语义不同，这里不能混用。
func (s *PerformanceReportService) externalJobIDForInternal(ctx context.Context, actorID, resourceID, reportID string) (string, error) {
	if !modelIdentity(actorID) || !modelIdentity(resourceID) || !modelIdentity(reportID) {
		return "", supply.ErrForbidden
	}
	const query = `
SELECT COALESCE(j.external_job_id, '')
FROM %s j
WHERE j.id = $1 AND j.resource_id = $2`
	var jobID string
	err := s.db.QueryRowContext(ctx, fmt.Sprintf(query, s.table("test_job")), reportID, resourceID).Scan(&jobID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", supply.ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("lookup report job: %w", err)
	}
	return strings.TrimSpace(jobID), nil
}

// ForSupplier 供应商侧取报告：报告必须挂在该供应商自己的申报行测试任务上。
//
// 申报行的 test_job_id / stress_job_id 分别对应连通性与压力测试；
// 任一命中即视为该供应商可见，不额外要求「当前仍被引用」——
// 历史报告在被新证据取代后仍应可下载，否则供应商无法复核当初的结论。
func (s *PerformanceReportService) ForSupplier(ctx context.Context, supplierID, submissionID, reportID string) (*supply.PerformanceReport, error) {
	if s == nil || s.fetcher == nil {
		return nil, supply.ErrDependencyUnavailable
	}
	if !modelIdentity(supplierID) || !modelIdentity(submissionID) || !modelIdentity(reportID) {
		return nil, supply.ErrForbidden
	}
	const query = `
SELECT j.external_job_id
FROM %s p
JOIN %s j ON j.id = p.test_job_id
WHERE p.id = $1
  AND EXISTS (
    SELECT 1
    FROM %s r
    JOIN %s sub ON sub.id = r.submission_id
    WHERE sub.supplier_id = $2
      AND sub.id = $3
      AND (r.test_job_id = j.id OR r.stress_job_id = j.id)
  )`
	var jobID string
	err := s.db.QueryRowContext(ctx, fmt.Sprintf(query,
		s.table("test_report"), s.table("test_job"), s.table("submission_row_with_config"), s.table("submission")),
		reportID, supplierID, submissionID).Scan(&jobID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, supply.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("lookup supplier report job: %w", err)
	}
	return s.fetch(ctx, jobID)
}

func (s *PerformanceReportService) fetch(ctx context.Context, jobID string) (*supply.PerformanceReport, error) {
	jobID = strings.TrimSpace(jobID)
	if !performanceReportJobID.MatchString(jobID) {
		// 没有平台任务号的报告（手工上传、历史桩数据）没有压测报告可拉。
		return nil, supply.ErrNotFound
	}
	content, err := s.fetcher.FetchPerformanceReport(ctx, jobID)
	if err != nil {
		return nil, err
	}
	return buildPerformanceReport(jobID, content)
}

// buildPerformanceReport 校验并构造对外文件。
//
// 单独抽出来是为了能脱库测试：平台一旦把错误体（JSON/HTML）当 200 返回，
// 这里必须拒绝，绝不能把一段文本存成 .xlsx 发给客户。
func buildPerformanceReport(jobID string, content []byte) (*supply.PerformanceReport, error) {
	if !performanceReportJobID.MatchString(jobID) {
		return nil, supply.ErrNotFound
	}
	if len(content) < 4 || !bytes.HasPrefix(content, xlsxMagic) {
		return nil, supply.ErrReadContract
	}
	return &supply.PerformanceReport{
		Name:        jobID + "_performance-report.xlsx",
		ContentType: "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
		Content:     content,
	}, nil
}
