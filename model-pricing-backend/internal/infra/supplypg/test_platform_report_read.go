package supplypg

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"model_bss/internal/domain/supply"
	tp "model_bss/internal/domain/testplatform"
	"model_bss/internal/infra/supplyfiles"
)

// TestReportReader 实现 A 侧模型广场要的 SupplyResourceReportReader。
//
// 一行"报告"对应一次测试任务（test_job），而不是一条 test_report：
// 任务在排队/运行中也要能在页面上看到，所以主体是 job，report 只是它的产物。
//
// 契约约束（见 internal/api/supply_resource_reports.go 的 validResourceReport）：
//   - Status 区分测试中、完成、执行失败和无结果
//   - 每个测试结论仅来自本任务；未测试的类别为 nil，不拼接其他任务结论
//   - CacheStats.Status ∈ PROVIDED / NOT_PROVIDED / NOT_APPLICABLE / NOT_TESTED
//
// 排队、运行及启动失败可没有 tested_at/finished_at，不伪造测试时间。
type TestReportReader struct {
	db        *sql.DB
	schema    string
	reportDir string
	// stressMinSuccessRate 是「有效成功率」的要求值（默认 0.995 = 99.5%）。
	// 只用于**生成提示文案**，判定通过与否一律用平台回传的 pressure_passed。
	stressMinSuccessRate float64
	// objects 与写入侧同源：报告正文在 COS 时按 key 取（2026-12-09）。
	objects *supplyfiles.COSObjectStore
}

// NewTestReportReader 构造读取器。reportDir 必须与写入侧一致。
// WithObjects 挂上 COS（必须与写入侧同一个 store，否则写进桶里读不回来）。
func (r *TestReportReader) WithObjects(store *supplyfiles.COSObjectStore) *TestReportReader {
	if r != nil {
		r.objects = store
	}
	return r
}

func NewTestReportReader(db *sql.DB, schema, reportDir string) (*TestReportReader, error) {
	if db == nil || !modelSchemaName.MatchString(schema) {
		return nil, mappingError("test report reader")
	}
	if strings.TrimSpace(reportDir) == "" {
		reportDir = filepath.Join("bin", "test-reports")
	}
	return &TestReportReader{db: db, schema: schema, reportDir: reportDir}, nil
}

// WithStressMinSuccessRate 注入「有效成功率」阈值（来自配置 stress_min_success_rate）。
// 传非法值（<=0 或 >=1）时忽略，保持默认 0.995。
func (r *TestReportReader) WithStressMinSuccessRate(rate float64) *TestReportReader {
	if r != nil && rate > 0 && rate < 1 {
		r.stressMinSuccessRate = rate
	}
	return r
}

// stressThreshold 返回阈值：未注入时用 0.995，与产品口径一致。
func (r *TestReportReader) stressThreshold() float64 {
	if r != nil && r.stressMinSuccessRate > 0 && r.stressMinSuccessRate < 1 {
		return r.stressMinSuccessRate
	}
	return 0.995
}

func (r *TestReportReader) table(name string) string { return r.schema + "." + name }

// reportRow 是一次任务连同其最新产物。
type reportRow struct {
	jobID              string
	status             string
	verdict            sql.NullString
	category           string
	createdAt          time.Time
	finishedAt         sql.NullTime
	testedAt           sql.NullTime
	operatorName       string
	fingerprint        sql.NullString
	currentFingerprint sql.NullString
	source             string
	reportID           sql.NullString
	connMS             sql.NullString
	connPassed         sql.NullBool
	stressPass         sql.NullBool
	rps                sql.NullString
	tps                sql.NullString
	hitTokens          sql.NullInt64
	inTokens           sql.NullInt64
	ratio              sql.NullString
	ratioAvail         sql.NullBool
	scene              sql.NullString
	reportFile         sql.NullString
	accessLineName     string
	accessLineSetup    bool
	diagnostics        []byte
	failureReason      string
	// 压测结论的来源字段（2026-12-09）：
	//   pressureGate = test_job.response_summary->>'pressure_passed'（平台判定，唯一事实）
	//   dataComplete = test_job.response_summary->>'data_complete'
	//   availability = test_report.availability（有效成功率 0..1）
	//   sampleCount  = test_report.sample_count（总请求数）
	pressureGate sql.NullString
	dataComplete sql.NullString
	availability sql.NullString
	sampleCount  sql.NullInt64
	// targetRPS / steadyRPS 来自 test_job.response_summary（只做展示，不参与判定）。
	targetRPS sql.NullString
	steadyRPS sql.NullString
}

const reportSelect = `
SELECT j.id::text, j.status, r.verdict, j.category, j.created_at, j.finished_at,
       r.id::text, r.connection_ms::text, r.connection_passed, r.stress_passed,
       r.rps::text, r.tps::text, r.cache_hit_tokens, r.cache_input_tokens, r.scene, r.report_file,
       r.cache_hit_ratio::text, r.cache_ratio_available, r.tested_at,
       COALESCE(st.name,''), j.target_fingerprint,
       CASE WHEN j.access_line_id IS NOT NULL THEN
           CASE WHEN line.deleted_at IS NULL AND j.access_line_test_current THEN j.target_fingerprint END
       WHEN j.request_payload->>'source'='ACCESS_LINE_DRAFT' THEN NULL
       ELSE (SELECT sr.test_fingerprint FROM %s.submission_row_with_config sr JOIN %s.submission h ON h.id=sr.submission_id AND h.kind='MODEL_NEW'
             WHERE sr.resource_id=j.resource_id ORDER BY sr.id DESC LIMIT 1) END,
       CASE WHEN j.request_payload->>'source'='ACCESS_LINE_DRAFT' THEN 'INTERNAL'
            ELSE COALESCE(NULLIF(j.request_payload->>'source',''),r.source,'') END,
       COALESCE(line.name,''), COALESCE(j.request_payload->>'source'='ACCESS_LINE_DRAFT', false),
       COALESCE(j.response_summary->>'pressure_passed',''), COALESCE(j.response_summary->>'data_complete',''),
       r.availability::text, r.sample_count,
       NULLIF(j.response_summary->>'target_rps',''), NULLIF(j.response_summary->>'steady_rps',''),
       j.response_summary->'report_diagnostics', COALESCE(j.failure_reason,'')
FROM %s.test_job j
LEFT JOIN %s.resource_access_line line ON line.id=j.access_line_id
LEFT JOIN LATERAL (
  SELECT id, verdict, connection_ms, connection_passed, stress_passed, rps, tps,
         cache_hit_tokens, cache_input_tokens, scene, report_file, cache_hit_ratio, cache_ratio_available, tested_at, tested_by,
         availability, sample_count, source
  FROM %s.test_report WHERE test_job_id = j.id AND resource_id = j.resource_id ORDER BY id DESC LIMIT 1
) r ON TRUE
LEFT JOIN %s.internal_staff st ON st.id=COALESCE(r.tested_by,j.created_by)`

const visibleResourceReport = `(j.request_payload->>'source' IS DISTINCT FROM 'ACCESS_LINE_DRAFT' OR j.access_line_id IS NOT NULL)`

func (r *TestReportReader) scanRows(rows *sql.Rows) ([]reportRow, error) {
	defer func() { _ = rows.Close() }()
	var result []reportRow
	for rows.Next() {
		var item reportRow
		if err := rows.Scan(&item.jobID, &item.status, &item.verdict, &item.category, &item.createdAt, &item.finishedAt,
			&item.reportID, &item.connMS, &item.connPassed, &item.stressPass, &item.rps, &item.tps,
			&item.hitTokens, &item.inTokens, &item.scene, &item.reportFile, &item.ratio, &item.ratioAvail,
			&item.testedAt, &item.operatorName, &item.fingerprint, &item.currentFingerprint, &item.source,
			&item.accessLineName, &item.accessLineSetup,
			&item.pressureGate, &item.dataComplete, &item.availability, &item.sampleCount,
			&item.targetRPS, &item.steadyRPS, &item.diagnostics, &item.failureReason); err != nil {
			return nil, err
		}
		result = append(result, item)
	}
	return result, rows.Err()
}

// List 分页列出某资源的测试记录（新的在前）。
func (r *TestReportReader) List(ctx context.Context, actorID, resourceID string, page, size int) (*supply.ResourceReportPage, error) {
	resource, err := parseID(resourceID)
	if err != nil {
		return nil, supply.ErrNotFound
	}
	if _, err := parseID(actorID); err != nil {
		return nil, supply.ErrForbidden
	}
	var total int64
	if err := r.db.QueryRowContext(ctx,
		`SELECT count(*) FROM `+r.table("test_job")+` j WHERE j.resource_id=$1 AND `+visibleResourceReport, resource).Scan(&total); err != nil {
		return nil, err
	}
	offset := (page - 1) * size
	rows, err := r.db.QueryContext(ctx, strings.ReplaceAll(reportSelect, "%s", r.schema)+
		`
WHERE j.resource_id = $1 AND `+visibleResourceReport+` ORDER BY j.id DESC LIMIT $2 OFFSET $3`, resource, size, offset)
	if err != nil {
		return nil, err
	}
	items, err := r.scanRows(rows)
	if err != nil {
		return nil, err
	}
	result := &supply.ResourceReportPage{List: []supply.ResourceReportView{}, Page: page, Size: size, Total: total}
	for _, item := range items {
		view, err := buildReportView(item, resourceID, r.stressThreshold(), nil)
		if err != nil {
			return nil, err
		}
		result.List = append(result.List, *view)
	}
	return result, nil
}

// Get 取单次测试记录详情（含可下载文件清单）。
func (r *TestReportReader) Get(ctx context.Context, actorID, resourceID, reportID string) (*supply.ResourceReportDetail, error) {
	return r.get(ctx, actorID, resourceID, reportID, true)
}

func (r *TestReportReader) get(ctx context.Context, actorID, resourceID, reportID string, includeDiagnostics bool) (*supply.ResourceReportDetail, error) {
	resource, err := parseID(resourceID)
	if err != nil {
		return nil, supply.ErrNotFound
	}
	jobID, err := parseID(reportID)
	if err != nil {
		return nil, supply.ErrNotFound
	}
	if _, err := parseID(actorID); err != nil {
		return nil, supply.ErrForbidden
	}
	rows, err := r.db.QueryContext(ctx, strings.ReplaceAll(reportSelect, "%s", r.schema)+
		`
WHERE j.resource_id = $1 AND j.id = $2 AND `+visibleResourceReport, resource, jobID)
	if err != nil {
		return nil, err
	}
	items, err := r.scanRows(rows)
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, supply.ErrNotFound
	}
	item := items[0]
	view, err := buildReportView(item, resourceID, r.stressThreshold(), nil)
	if err != nil {
		return nil, err
	}
	detail := &supply.ResourceReportDetail{ResourceReportView: *view, Files: []supply.ResourceReportFile{}}
	if item.reportFile.Valid && strings.TrimSpace(item.reportFile.String) != "" {
		// report_file 里现在可能是 COS key（带 "/"），也可能是不含 "/" 的历史本地文件名。
		// 契约要求 Name 是纯文件名，所以这里拆成两个：Name 给前端展示，Key 给下载用。
		raw := strings.TrimSpace(item.reportFile.String)
		detail.Files = append(detail.Files, supply.ResourceReportFile{
			ID: item.reportID.String, Name: filepath.Base(raw), Key: raw, CanDownload: true,
		})
	}
	if !includeDiagnostics {
		return detail, nil
	}
	_ = json.Unmarshal(item.diagnostics, &detail.Diagnostics)
	if detail.Diagnostics == nil && len(detail.Files) > 0 {
		detail.Diagnostics = r.archivedDiagnostics(ctx, item, resourceID, detail.Files[0])
	}
	if view.Status == "FAILED" && (detail.Diagnostics == nil || detail.Diagnostics.Error == "") {
		if issue := tp.ReportError(item.failureReason); issue != "" {
			if detail.Diagnostics == nil {
				detail.Diagnostics = &tp.ReportDiagnostics{}
			}
			detail.Diagnostics.Error = issue
		}
	}
	return detail, nil
}

func (r *TestReportReader) archivedDiagnostics(ctx context.Context, item reportRow, resourceID string, file supply.ResourceReportFile) *tp.ReportDiagnostics {
	prefix := "special-reports"
	switch item.category {
	case "protocolprobe":
	case "stress":
		prefix = "stress-reports"
	default:
		return nil
	}
	name := item.reportID.String + ".json"
	archiveKey := prefix + "/" + resourceID + "/" + item.reportID.String + "/" + name
	if file.Key != name && file.Key != archiveKey {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	content, err := r.openReportFile(ctx, file.Name, file.Key)
	if err != nil {
		return nil
	}
	defer content.Body.Close()
	archived, err := io.ReadAll(io.LimitReader(content.Body, 8<<20))
	if err != nil {
		return nil
	}
	return tp.ExtractReportDiagnostics(tp.JobState{}, archived)
}

// OpenFile 读取本地报告副本。报告正文在收口时已落盘，不依赖平台可达性。
func (r *TestReportReader) OpenFile(ctx context.Context, actorID, resourceID, reportID, fileID string) (*supply.ResourceReportFileContent, error) {
	detail, err := r.get(ctx, actorID, resourceID, reportID, false)
	if err != nil {
		return nil, err
	}
	var name, key string
	for _, file := range detail.Files {
		if file.ID == fileID {
			name = file.Name
			key = file.Key
			break
		}
	}
	if name == "" {
		return nil, supply.ErrForbidden
	}
	return r.openReportFile(ctx, name, key)
}

func (r *TestReportReader) openReportFile(ctx context.Context, name, key string) (*supply.ResourceReportFileContent, error) {
	// Key 带层级目录 → 是 COS 对象；否则是历史本地文件名，继续走磁盘。
	if strings.Contains(key, "/") {
		if r.objects == nil {
			return nil, supply.ErrNotFound
		}
		body, err := r.objects.Get(ctx, key)
		if err != nil {
			return nil, supply.ErrNotFound
		}
		contentType := "application/json"
		if strings.HasSuffix(key, ".md") {
			contentType = "text/markdown; charset=utf-8"
		}
		return &supply.ResourceReportFileContent{
			Name: name, ContentType: contentType, Size: int64(len(body)),
			Body: io.NopCloser(bytes.NewReader(body)),
		}, nil
	}
	if filepath.Base(name) != name || strings.ContainsAny(name, `/\\`) {
		return nil, supply.ErrReadContract
	}
	handle, err := os.Open(filepath.Join(r.reportDir, name))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, supply.ErrNotFound
		}
		return nil, err
	}
	info, err := handle.Stat()
	if err != nil {
		_ = handle.Close()
		return nil, err
	}
	return &supply.ResourceReportFileContent{
		Name: name, ContentType: "text/plain", Size: info.Size(), Body: io.NopCloser(handle),
	}, nil
}

// buildReportView 把一行数据翻译成 A 侧契约要求的投影。
func buildReportView(row reportRow, resourceID string, stressMinSuccessRate float64, _ map[string]string) (*supply.ResourceReportView, error) {
	if _, err := parseID(row.jobID); err != nil {
		return nil, supply.ErrReadContract
	}
	view := &supply.ResourceReportView{
		ID: row.jobID, ResourceID: resourceID, CreatedAt: row.createdAt,
		TestJobID: row.jobID, TestReportID: row.reportID.String, Verdict: row.verdict.String,
		TestItem: row.category, OperatorName: row.operatorName, Scene: strings.TrimSpace(row.scene.String),
		AccessLineName: row.accessLineName, AccessLineSetup: row.accessLineSetup,
		CacheStats: supply.ResourceCacheStats{ReportID: row.jobID},
	}
	matches := row.fingerprint.Valid && row.currentFingerprint.Valid && strings.TrimSpace(row.fingerprint.String) != "" && row.fingerprint.String == row.currentFingerprint.String
	view.TargetMatches = &matches
	if row.source == "INTERNAL" || row.source == "SUPPLIER" {
		view.Source = row.source
	}
	if row.testedAt.Valid {
		tested := row.testedAt.Time.UTC()
		view.TestedAt = &tested
	}

	switch row.status {
	case "QUEUED", "RUNNING", "SCHEDULED", "PAUSED":
		view.Status = "RUNNING"
		view.CacheStats.Status = "NOT_TESTED"
		return view, nil
	case "SUCCEEDED":
		view.Status = "COMPLETED"
		if !row.reportID.Valid && !row.connPassed.Valid && !row.stressPass.Valid {
			view.Status = "NO_RESULT"
		}
	case "FAILED", "ABORTED", "CANCELED":
		view.Status = "FAILED"
	default:
		view.Status = "FAILED"
	}
	if !row.finishedAt.Valid {
		view.FinishedAt = nil
		if row.testedAt.Valid {
			finished := row.testedAt.Time.UTC()
			view.FinishedAt = &finished
		}
	} else {
		finished := row.finishedAt.Time
		view.FinishedAt = &finished
	}

	if row.connPassed.Valid && !(row.category == "protocolprobe" && strings.EqualFold(row.verdict.String, "inconclusive")) {
		value := row.connPassed.Bool
		view.ConnectivityPassed = &value
	}
	if row.stressPass.Valid {
		value := row.stressPass.Bool
		view.PressurePassed = &value
	}

	// 压测结论：通过与否**只认平台回传的 pressure_passed**（response_summary 里），
	// 平台没回这个字段时才退回到 test_report.stress_passed。本地不重算阈值。
	if dataComplete := parseJSONBool(row.dataComplete); dataComplete != nil {
		view.DataComplete = dataComplete
	}
	if view.Status == "COMPLETED" && strings.EqualFold(strings.TrimSpace(row.category), "stress") {
		view.Stress = buildStressConclusion(row, stressMinSuccessRate)
		view.TargetRPS = decimalPtr(row.targetRPS)
		view.SteadyRPS = decimalPtr(row.steadyRPS)
	}

	view.Metrics = supply.ResourceReportMetrics{
		ConnectionMS: decimalPtr(row.connMS),
		RPS:          decimalPtr(row.rps),
		TPS:          decimalPtr(row.tps),
	}
	view.CacheStats.Status = "NOT_PROVIDED"
	if row.scene.Valid && strings.TrimSpace(row.scene.String) != "" {
		view.CacheStats.Scene = strings.TrimSpace(row.scene.String)
	}
	switch {
	case row.hitTokens.Valid && row.inTokens.Valid && row.inTokens.Int64 > 0 &&
		row.hitTokens.Int64 >= 0 && row.hitTokens.Int64 <= row.inTokens.Int64:
		// 有 Token 明细：按 token 口径给，比率由 A 侧反算。
		view.CacheStats.Status = "PROVIDED"
		view.CacheStats.HitTokens = strconv.FormatInt(row.hitTokens.Int64, 10)
		view.CacheStats.InputTokens = strconv.FormatInt(row.inTokens.Int64, 10)
	case row.ratioAvail.Valid && row.ratioAvail.Bool && row.ratio.Valid:
		// 只有平台上报的比率（Q4）：直接给比率，不反算 Token。
		if percent := decimalPtr(row.ratio); percent != nil {
			view.CacheStats.Status = "PROVIDED"
			view.CacheStats.HitPercent = *percent
		}
	}
	return view, nil
}

// reportMetricPattern 限制指标为无符号十进制，负值与科学计数法一律视为缺失。
var reportMetricPattern = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?$`)

// decimalPtr 把数值列转成契约要求的十进制字符串；非法值视为缺失。
func decimalPtr(value sql.NullString) *string {
	if !value.Valid || !reportMetricPattern.MatchString(value.String) {
		return nil
	}
	trimmed := value.String
	return &trimmed
}

// UploadedReportView 是外部上传的专项报告（没有平台测试任务）。
type UploadedReportView struct {
	ID           string    `json:"id"`
	FileName     string    `json:"file_name"`
	Format       string    `json:"format"`
	Scene        string    `json:"scene"`
	UploadedAt   time.Time `json:"uploaded_at"`
	OperatorName string    `json:"operator_name"`
	TestType     string    `json:"test_type,omitempty"`
	TestName     string    `json:"test_name,omitempty"`
	TestedAt     string    `json:"tested_at,omitempty"`
	Tester       string    `json:"tester,omitempty"`
	Note         string    `json:"note,omitempty"`
}

// ListUploadedReports 只列 source='UPLOADED' 的报告。它们不参与准入判定，
// 因此与基于 test_job 的测试报告历史分开返回。
func (r *TestReportReader) ListUploadedReports(ctx context.Context, resourceID string) ([]UploadedReportView, error) {
	if r == nil || r.db == nil {
		return nil, supply.ErrDependencyUnavailable
	}
	if _, err := parseID(resourceID); err != nil {
		return nil, err
	}
	rows, err := r.db.QueryContext(ctx, `SELECT p.id::text,coalesce(p.report_file,''),coalesce(p.report_format,''),coalesce(p.scene,''),p.tested_at,COALESCE(st.name,''),
       COALESCE(p.upload_test_type,''),COALESCE(p.upload_test_name,''),
       COALESCE(to_char(p.upload_tested_at,'YYYY-MM-DD'),''),COALESCE(p.upload_tester,''),COALESCE(p.upload_note,'')
FROM `+r.table("test_report")+` p LEFT JOIN `+r.table("internal_staff")+` st ON st.id=p.tested_by
WHERE p.resource_id=$1::bigint AND p.source='UPLOADED' ORDER BY p.tested_at DESC,p.id DESC LIMIT 100`, resourceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []UploadedReportView{}
	for rows.Next() {
		var item UploadedReportView
		if err := rows.Scan(&item.ID, &item.FileName, &item.Format, &item.Scene, &item.UploadedAt, &item.OperatorName,
			&item.TestType, &item.TestName, &item.TestedAt, &item.Tester, &item.Note); err != nil {
			return nil, err
		}
		item.UploadedAt = item.UploadedAt.UTC()
		list = append(list, item)
	}
	return list, rows.Err()
}

// buildStressConclusion 把"平台判定 + 有效成功率"翻成一句人话。
//
// 硬规则（2026-12-09 用户明确）：任何「X% 低于 Y%」都必须写清指标全名，
// 只写「9% < 99.5%」等于没说。指标全名统一叫「有效成功率」。
func buildStressConclusion(row reportRow, minSuccessRate float64) *supply.StressConclusion {
	if minSuccessRate <= 0 || minSuccessRate >= 1 {
		minSuccessRate = 0.995
	}
	thresholdText := strconv.FormatFloat(minSuccessRate*100, 'f', -1, 64)

	platformPassed, platformKnown := platformPressureVerdict(row)
	availability, ok := parseRatio(row.availability)

	// 一条成功率都没有：没有判定依据，连"平台说通过"也不采信（红线：不能当通过）。
	if !ok {
		conclusion := &supply.StressConclusion{
			Pending: true,
			Message: "平台未回传有效成功率，无法判断是否达标" + otherMetricsText(row),
			// 阈值也带上：界面要能说"要求 ≥99.5%"
			ThresholdPercent: thresholdText,
		}
		if platformKnown {
			value := platformPassed
			conclusion.PlatformPassed = &value
		}
		return conclusion
	}

	// 判定口径（2026-12-09 产品决策）：**只看有效成功率**，>= 阈值即通过。
	// 平台的 pressure_passed 是含 RPS 目标的综合判定，不参与我们的判定，
	// 但两边不一致时要如实说明差异（见 PlatformNote）。
	passed := availability >= minSuccessRate
	conclusion := &supply.StressConclusion{
		Passed:              passed,
		AvailabilityPercent: strconv.FormatFloat(availability*100, 'f', 1, 64),
		ThresholdPercent:    thresholdText,
	}
	if platformKnown {
		value := platformPassed
		conclusion.PlatformPassed = &value
	}
	if row.sampleCount.Valid && row.sampleCount.Int64 > 0 {
		sample := int(row.sampleCount.Int64)
		conclusion.SampleCount = &sample
		success := int(math.Round(availability * float64(sample)))
		if success < 0 {
			success = 0
		}
		if success > sample {
			success = sample
		}
		conclusion.SuccessCount = &success
	}

	switch {
	case passed && conclusion.SampleCount != nil:
		conclusion.Message = fmt.Sprintf("有效成功率 %s%%（成功 %d / 总计 %d）",
			conclusion.AvailabilityPercent, *conclusion.SuccessCount, *conclusion.SampleCount)
	case passed:
		conclusion.Message = fmt.Sprintf("有效成功率 %s%%", conclusion.AvailabilityPercent)
	case conclusion.SampleCount != nil:
		conclusion.Message = fmt.Sprintf("有效成功率 %s%%，低于要求 %s%%（成功 %d / 总计 %d）",
			conclusion.AvailabilityPercent, thresholdText, *conclusion.SuccessCount, *conclusion.SampleCount)
	default:
		conclusion.Message = fmt.Sprintf("有效成功率 %s%%，低于要求 %s%%",
			conclusion.AvailabilityPercent, thresholdText)
	}

	// 通过但平台判否：说明差异，别让用户以为两边数据打架。
	if passed && platformKnown && !platformPassed {
		conclusion.PlatformNote = platformDifferenceNote(row, thresholdText)
	}
	return conclusion
}

// platformDifferenceNote 解释"平台判未通过、我们按成功率判通过"的原因。
// 平台把 RPS 是否达到目标也算进 pressure_passed；我们只认成功率。
func platformDifferenceNote(row reportRow, thresholdText string) string {
	detail := "平台综合判定未通过"
	target := decimalPtr(row.targetRPS)
	actual := decimalPtr(row.rps)
	switch {
	case target != nil && actual != nil:
		detail = fmt.Sprintf("平台综合判定未通过（可能因 RPS 未达目标 %s，实际 %s）", *target, *actual)
	case actual != nil:
		detail = fmt.Sprintf("平台综合判定未通过（可能因 RPS %s 未达平台目标）", *actual)
	}
	return detail + fmt.Sprintf("；本平台按有效成功率（要求 %s%%）判定", thresholdText)
}

// platformPressureVerdict 取平台判定：优先 response_summary.pressure_passed，
// 缺字段时回落到 test_report.stress_passed。两者都没有就返回 known=false。
func platformPressureVerdict(row reportRow) (passed bool, known bool) {
	if value := parseJSONBool(row.pressureGate); value != nil {
		return *value, true
	}
	if row.stressPass.Valid {
		return row.stressPass.Bool, true
	}
	return false, false
}

// parseJSONBool 解析 response_summary 里以文本取出的布尔字段（"true"/"false"/""）。
func parseJSONBool(raw sql.NullString) *bool {
	if !raw.Valid {
		return nil
	}
	switch strings.ToLower(strings.TrimSpace(raw.String)) {
	case "true":
		value := true
		return &value
	case "false":
		value := false
		return &value
	default:
		return nil
	}
}

// parseRatio 解析 numeric 文本形式的比率（0..1）。
func parseRatio(raw sql.NullString) (float64, bool) {
	if !raw.Valid || strings.TrimSpace(raw.String) == "" {
		return 0, false
	}
	value, err := strconv.ParseFloat(strings.TrimSpace(raw.String), 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value < 0 || value > 1 {
		return 0, false
	}
	return value, true
}

// otherMetricsText 在没有成功率时，把还拿得到的指标摆出来，别让结论只剩一句"不知道"。
//
// 形如：「（其他指标：RPS 6.72、缓存命中率 99.94%；接入状态不会推进）」
// 一项都没有时只给后半句。
func otherMetricsText(row reportRow) string {
	var parts []string
	if v := decimalPtr(row.rps); v != nil {
		parts = append(parts, "RPS "+*v)
	}
	if row.ratioAvail.Valid && row.ratioAvail.Bool {
		if v := decimalPtr(row.ratio); v != nil {
			parts = append(parts, "缓存命中率 "+*v+"%")
		}
	}
	detail := "；接入状态不会推进"
	if len(parts) > 0 {
		detail = "（其他指标：" + strings.Join(parts, "、") + "）" + detail
	}
	return detail
}
