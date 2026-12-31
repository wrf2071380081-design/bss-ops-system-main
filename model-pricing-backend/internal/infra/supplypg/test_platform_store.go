package supplypg

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"model_bss/internal/domain/supply"
	tpdomain "model_bss/internal/domain/testplatform"
	"model_bss/internal/infra/supplyfiles"
)

// TestPlatformStore 落库测试任务与报告。
//
// 管理 test_job / test_report 及报告正文存储，资源控制快照由 ResourceStateStore 维护
// （平台会按 report_retention_days 归档，归档后下载接口返回 404）。
type TestPlatformStore struct {
	db        *sql.DB
	schema    string
	reportDir string
	// state 是 A 线资源状态存储；只有它能把 resource.state 的变更写成控制快照。
	// 为 nil 时不做状态迁移（宁可少一次迁移，也不绕过快照改列）。
	state *ResourceStateStore
	// objects 非空时报告正文写 COS（stress-reports/…、special-reports/…），
	// 数据库只存 key；为空则落本地 reportDir（开发环境兜底）。
	objects *supplyfiles.COSObjectStore
	// stressMinSuccessRate 是压测「有效成功率」的通过阈值（默认 0.995）。
	// 2026-12-09 起压测是否通过按它判定，不再采信平台的 pressure_passed（含 RPS 综合判定）。
	stressMinSuccessRate float64
}

var _ tpdomain.Store = (*TestPlatformStore)(nil)

// NewTestPlatformStore 构造存储。reportDir 为空时用 bin/test-reports。
func NewTestPlatformStore(db *sql.DB, schema, reportDir string) (*TestPlatformStore, error) {
	if db == nil || !modelSchemaName.MatchString(schema) {
		return nil, mappingError("test platform store")
	}
	if strings.TrimSpace(reportDir) == "" {
		reportDir = filepath.Join("bin", "test-reports")
	}
	return &TestPlatformStore{db: db, schema: schema, reportDir: reportDir}, nil
}

func (s *TestPlatformStore) table(name string) string { return s.schema + "." + name }

// CreateJob 建本地任务行，created=false 表示「同一受测目标已经有活跃任务」。
//
// 去重靠库上的部分唯一索引 uk_test_job_active_target
// (resource_id, category, NULLIF(target_fingerprint,”)) WHERE status IN ('QUEUED','RUNNING')：
// 插入撞上就回查那一条，交给调用方复用。这样并发发起只会有一单真正落库。
//
// 为什么不再只靠幂等键：批量发起时键里带纳秒，永远唯一；而按键去重又会把
// 「同键但受测目标已经变了」的重测请求错误地复用到旧任务上。键保留为记录用途，
// 只在「同键 + 同目标 + 仍在跑」时兜一层。
func (s *TestPlatformStore) CreateJob(ctx context.Context, rec tpdomain.NewJobRecord) (string, bool, error) {
	resourceID, err := parseID(rec.ResourceID)
	if err != nil {
		return "", false, err
	}
	var q rowQuerier = s.db
	supplierTest := rec.Source == "SUPPLIER"
	if rec.AccessLineID > 0 || rec.Source == tpdomain.SourceAccessLineDraft {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return "", false, err
		}
		defer tx.Rollback()
		if rec.AccessLineID > 0 {
			err = lockAccessLineForTest(ctx, tx, rec.ResourceID, rec.ActorID, rec.AccessLineID, rec.ExpectedAccessLineRevision)
		} else {
			err = lockResourceAccessTarget(ctx, tx, rec.ResourceID, rec.ActorID)
		}
		if err != nil {
			return "", false, err
		}
		q = tx
	} else if supplierTest || rec.Source == "INTERNAL" {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return "", false, err
		}
		defer tx.Rollback()
		if rec.Source == "INTERNAL" && s.schema == "public" {
			if err := lockResourceAccessSupplier(ctx, tx, rec.ResourceID); err != nil {
				return "", false, err
			}
			var assigned bool
			if err := tx.QueryRowContext(ctx, `SELECT `+resourceAccessAssigneeSQL+resourceAccessTargetFromSQL,
				rec.ResourceID, rec.ActorID).Scan(&assigned); err != nil {
				return "", false, err
			}
			if !assigned {
				return "", false, supply.ErrForbidden
			}
		}
		// 同撤回、送审共用单头锁，只在本地任务入队期间持有。
		var status string
		err = tx.QueryRowContext(ctx, `
SELECT h.status FROM `+s.table("submission")+` h
JOIN `+s.table("submission_row_with_config")+` r ON r.submission_id=h.id
JOIN `+s.table("resource")+` res ON res.id=r.resource_id
WHERE r.resource_id=$1 AND r.supplier_id=h.supplier_id AND h.kind='MODEL_NEW'
  AND (($2 AND h.supplier_id=$3) OR (NOT $2 AND NOT res.ever_admitted))
  AND (NOT $2 OR r.row_status<>'CANCELED')
ORDER BY r.id DESC LIMIT 1 FOR NO KEY UPDATE OF h`, resourceID, supplierTest, rec.ActorID).Scan(&status)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", false, err
		}
		if (supplierTest && !slices.Contains(editableModelSubmissionStatuses, status)) ||
			status == "WITHDRAWN" || status == "REJECTED" {
			return "", false, supply.ErrRevisionConflict
		}
		q = tx
	}
	fingerprint := strings.TrimSpace(rec.TargetFingerprint)
	key := strings.TrimSpace(rec.IdempotencyKey)
	if key != "" {
		var existing string
		err := q.QueryRowContext(ctx, `
SELECT id::text FROM `+s.table("test_job")+`
WHERE idempotency_key=$1 AND COALESCE(target_fingerprint,'')=$2 AND category=$3 AND status IN ('QUEUED','RUNNING','SCHEDULED','PAUSED')
ORDER BY id DESC LIMIT 1`, key, fingerprint, string(rec.Category)).Scan(&existing)
		if err == nil {
			return existing, false, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return "", false, err
		}
	}
	if rec.AccessLineID > 0 {
		var running bool
		if err := q.QueryRowContext(ctx, `SELECT `+accessLineTestRunningSQL+`
FROM public.resource_access_line l WHERE l.id=$1`, rec.AccessLineID).Scan(&running); err != nil {
			return "", false, err
		}
		if running {
			return "", false, supply.ErrTestInProgress
		}
	}
	payload := "null"
	if len(rec.RequestPayload) > 0 && json.Valid(rec.RequestPayload) {
		payload = string(rec.RequestPayload)
	}
	var actor any
	if id, err := strconv.ParseInt(strings.TrimSpace(rec.ActorID), 10, 64); err == nil && id > 0 {
		actor = id
	}
	var reviewOf any
	if id, err := strconv.ParseInt(strings.TrimSpace(rec.ReviewOf), 10, 64); err == nil && id > 0 {
		reviewOf = id
	}
	status := rec.Status
	if status == "" {
		status = "QUEUED"
	}
	var id string
	columns := "resource_id,category,idempotency_key,status,request_payload,review_of_job_id,created_by,created_at,target_fingerprint"
	values := "$1,$2,NULLIF($3,''),$4,$5::jsonb,$6,$7,$8,NULLIF($9,'')"
	args := []any{resourceID, string(rec.Category), key, status, payload, reviewOf, actor, time.Now().UTC(), fingerprint}
	if rec.AccessLineID > 0 {
		columns += ",access_line_id,access_line_test_current"
		values += ",$10,true"
		args = append(args, rec.AccessLineID)
	}
	err = q.QueryRowContext(ctx, `
INSERT INTO `+s.table("test_job")+`(`+columns+`)
VALUES (`+values+`)
ON CONFLICT DO NOTHING
RETURNING id::text`, args...).Scan(&id)
	if err == nil {
		if tx, ok := q.(*sql.Tx); ok {
			if err := tx.Commit(); err != nil {
				return "", false, err
			}
		}
		return id, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", false, err
	}
	// 没插进去 = 撞上了「同一受测目标已有活跃任务」的唯一索引：复用那一条。
	existing, findErr := s.activeJobID(ctx, q, resourceID, string(rec.Category), fingerprint)
	if findErr != nil {
		return "", false, findErr
	}
	if existing == "" {
		return "", false, errors.New("test platform: create job conflicted but no active job found")
	}
	return existing, false, nil
}

// activeJobID 找同一资源+类别+受测目标下正在排队/运行的任务。
func (s *TestPlatformStore) activeJobID(ctx context.Context, q rowQuerier, resourceID int64, category, fingerprint string) (string, error) {
	var id string
	err := q.QueryRowContext(ctx, `
SELECT id::text FROM `+s.table("test_job")+`
WHERE resource_id=$1 AND category=$2 AND COALESCE(target_fingerprint,'')=$3 AND status IN ('QUEUED','RUNNING')
ORDER BY id DESC LIMIT 1`, resourceID, category, fingerprint).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return id, nil
}

// FailJob 把任务收成 FAILED。发起时平台没受理就立刻调用，
// 避免留下永远 QUEUED 的僵尸（既占去重槽位，又永远轮询不到）。
func (s *TestPlatformStore) FailJob(ctx context.Context, localID, reason string) error {
	id, err := parseID(localID)
	if err != nil {
		return err
	}
	// $2 必须显式 ::text：jsonb_build_object 里 PG 推断不出参数类型，
	// 会报 "could not determine data type of parameter $2"（2026-11-23 实测，
	// 这条错把真正的 40001 原因盖住了，排查绕了很远）。
	_, err = s.db.ExecContext(ctx, `UPDATE `+s.table("test_job")+`
SET status='FAILED', finished_at=now(),
    failure_reason = NULLIF($2::text,''),
    response_summary = COALESCE(response_summary,'{}'::jsonb) || jsonb_build_object('start_error',$2::text)
WHERE id=$1 AND status IN ('QUEUED','RUNNING')`, id, strings.TrimSpace(reason))
	return err
}

// FailOrphans 收掉「建了本地单但一直没拿到平台任务号」的僵尸任务。
// 进程在 CreateJob 与 AttachExternalJob 之间挂掉会留下这种行。
func (s *TestPlatformStore) FailOrphans(ctx context.Context, olderThan time.Duration) (int64, error) {
	if olderThan <= 0 {
		olderThan = 10 * time.Minute
	}
	result, err := s.db.ExecContext(ctx, `UPDATE `+s.table("test_job")+`
SET status='FAILED', finished_at=now(),
    response_summary = COALESCE(response_summary,'{}'::jsonb) || jsonb_build_object('start_error','orphan: platform job id never attached')
WHERE status IN ('QUEUED','RUNNING') AND external_job_id IS NULL AND created_at < $1`,
		time.Now().UTC().Add(-olderThan))
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// AttachExternalJob 回填平台任务号与最新状态。
func (s *TestPlatformStore) AttachExternalJob(ctx context.Context, localID, externalID, status string) error {
	id, err := parseID(localID)
	if err != nil {
		return err
	}
	if strings.TrimSpace(externalID) == "" {
		return errors.New("test platform: empty external job id")
	}
	if status == "" {
		status = "QUEUED"
	}
	_, err = s.db.ExecContext(ctx, `UPDATE `+s.table("test_job")+`
SET external_job_id=$2, status=$3 WHERE id=$1`, id, strings.TrimSpace(externalID), status)
	return err
}

// PendingJobs 取未终态且已有平台任务号的任务。
func (s *TestPlatformStore) PendingJobs(ctx context.Context, limit int) ([]tpdomain.PendingJob, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT id::text, resource_id::text, external_job_id, category, status, created_at
FROM `+s.table("test_job")+`
WHERE status IN ('QUEUED','RUNNING') AND external_job_id IS NOT NULL
ORDER BY id LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var result []tpdomain.PendingJob
	for rows.Next() {
		var item tpdomain.PendingJob
		var category string
		if err := rows.Scan(&item.ID, &item.ResourceID, &item.ExternalJobID, &category, &item.Status, &item.CreatedAt); err != nil {
			return nil, err
		}
		item.Category = tpdomain.Category(category)
		result = append(result, item)
	}
	return result, rows.Err()
}

// CompleteJob 收口一个任务：更新任务行，成功时写报告行与本地副本。
func (s *TestPlatformStore) CompleteJob(ctx context.Context, done tpdomain.Completion) (string, error) {
	jobID, err := parseID(done.JobID)
	if err != nil {
		return "", err
	}
	resourceID, err := parseID(done.ResourceID)
	if err != nil {
		return "", err
	}
	summary := "null"
	if len(done.ResponseSummary) > 0 && json.Valid(done.ResponseSummary) {
		summary = string(done.ResponseSummary)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()

	// 失败原因：优先用平台回传的 error/message 字段，没有再落状态本身。
	failureReason := ""
	if done.FinalStatus != "SUCCEEDED" {
		var probe struct {
			Error   any    `json:"error"`
			Message string `json:"message"`
		}
		if json.Unmarshal([]byte(summary), &probe) == nil {
			if probe.Message != "" {
				failureReason = probe.Message
			} else if probe.Error != nil {
				if b, e := json.Marshal(probe.Error); e == nil {
					failureReason = string(b)
				}
			}
		}
		if failureReason == "" {
			failureReason = "平台任务状态：" + done.FinalStatus
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE `+s.table("test_job")+`
SET status=$2, verdict=NULLIF($3,''), response_summary=$4::jsonb, finished_at=$5,
    failure_reason=NULLIF($6,'') WHERE id=$1`,
		jobID, done.FinalStatus, done.Verdict, summary, done.FinishedAt.UTC(), failureReason); err != nil {
		return "", err
	}
	// Internal stress evidence updates the stress slot only. Supplier connectivity
	// has already been attached to its exact row and checked by fingerprint.
	if _, err := tx.ExecContext(ctx, `
UPDATE `+s.table("submission_row_with_config")+` r
SET stress_job_id=j.id,stress_fingerprint=j.target_fingerprint
FROM `+s.table("test_job")+` j
WHERE j.id=$1 AND j.category='stress' AND (r.stress_job_id IS NULL OR r.stress_job_id<=j.id)
 AND j.request_payload->>'source' IS DISTINCT FROM 'ACCESS_LINE_DRAFT'
 AND r.id=(SELECT sr.id FROM `+s.table("submission_row_with_config")+` sr
 JOIN `+s.table("submission")+` h ON h.id=sr.submission_id AND h.kind='MODEL_NEW'
 WHERE sr.resource_id=$2 AND sr.row_status<>'CANCELED' ORDER BY sr.id DESC LIMIT 1)`, jobID, resourceID); err != nil {
		return "", err
	}
	if done.FinalStatus != "SUCCEEDED" || len(done.ReportJSON) == 0 {
		if err := writeConfiguredConnectivity(ctx, tx, s.table("submission_row_with_config"), s.table("test_job"), s.table("test_report"), jobID); err != nil {
			return "", err
		}
		if err := tx.Commit(); err != nil {
			return "", err
		}
		return "", nil
	}

	var testedBy any
	if id, err := strconv.ParseInt(strings.TrimSpace(done.TestedBy), 10, 64); err == nil && id > 0 {
		testedBy = id
	}
	var reportID int64
	// 报告已存在时按任务号复用，避免重复收口写出两行。
	err = tx.QueryRowContext(ctx, `SELECT id FROM `+s.table("test_report")+` WHERE test_job_id=$1 ORDER BY id DESC LIMIT 1`, jobID).Scan(&reportID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if errors.Is(err, sql.ErrNoRows) {
		outcome := done.Outcome
		err = tx.QueryRowContext(ctx, `
INSERT INTO `+s.table("test_report")+`(
  test_job_id, resource_id, connection_ms, connection_passed, stress_passed, rps, tps,
  verdict, report_format, report_file, scene, tested_by, tested_at, created_at,
  cache_hit_tokens, cache_input_tokens, cache_hit_ratio, cache_ratio_available, source,
  availability, sample_count, error_rate)
VALUES ($1,$2,$3::numeric,$4,$5,$6::numeric,$7::numeric,$8,$9,$10,$11,$12,$13,$13,$14,$15,$16::numeric,$17,
        -- 证据来源（任务 19 §2.4）：平台任务里带着"谁发起的"（INTERNAL 内部补测 / SUPPLIER 供应商自测），
        -- 必须落到 test_report.source 上。之前这一列没写，平台跑回来的报告 source 是空串，
        -- 报告页无法区分"真跑"与"模拟"，也就无法证明没拿 SIMULATED 冒充通过。
        COALESCE(NULLIF((SELECT NULLIF(request_payload->>'source','ACCESS_LINE_DRAFT') FROM `+s.table("test_job")+` WHERE id=$1), ''), 'INTERNAL'),
        $18::numeric, $19::integer, $20::numeric)
RETURNING id`,
			jobID, resourceID, outcomeValue(outcome.ConnectionMS), outcome.ConnectivityPassed, outcome.PressurePassed,
			outcomeValue(outcome.RPS), outcomeValue(outcome.TPS), done.Verdict, "json", "", outcome.Scene,
			testedBy, done.FinishedAt.UTC(), outcome.CacheHitTokens, outcome.CacheInputTokens,
			outcomeValue(outcome.CacheRatioPercent), outcome.CacheRatioProvided,
			outcomeValue(outcome.Availability), intOrNil(outcome.SampleCount), errorRateValue(outcome)).Scan(&reportID)
		if err != nil {
			return "", err
		}
	}

	// 状态机（2026-11-23）：连通性通过后资源进入 PENDING_ACCESS（已测试），
	// 只有"已测试"才允许登记接入变 ADMITTED。之前没有这一层，
	// 于是出现"测完了还显示待测试、一接入就直接已接入"。
	// 判据改成"这个任务产出的报告里 connection_passed 为真"：
	// 平台回调的 verdict 可能为空（只有轮询才带），之前用它判就把 82/83 漏掉了。
	// 状态迁移必须走 A 线控制快照（见 markTested 注释）：**绝不直接 UPDATE resource.state**，
	// 否则列与 operation_log 里的快照不一致，读侧 `resource_read` 会判 409「资源与控制快照不一致」
	// （2026-12-01 实测：内部补测一通过，资源详情就打不开了）。
	if done.FinalStatus == "SUCCEEDED" {
		if err := s.markTested(ctx, tx, resourceID, jobID); err != nil {
			return "", err
		}
	}
	// 回调先到、轮询后补 verdict 的情况：以任务上的 verdict 为准校正报告，避免
	// 报告一直停在 connection_passed=false（2026-11-23：状态因此不进"已测试"）。
	if strings.EqualFold(strings.TrimSpace(done.Verdict), "pass") || done.Outcome.ConnectivityPassed {
		if _, err := tx.ExecContext(ctx, `UPDATE `+s.table("test_report")+`
SET connection_passed = CASE WHEN $2 THEN true ELSE connection_passed END
WHERE id=$1`, reportID, done.Outcome.ConnectivityPassed); err != nil {
			return "", err
		}
	}
	prefix := "special-reports"
	if strings.EqualFold(string(done.Category), "stress") {
		prefix = "stress-reports"
	}
	fileName, fileErr := s.writeReportFiles(reportID, prefix, strconv.FormatInt(resourceID, 10), done.ReportJSON, done.ReportMD)
	if fileErr != nil {
		return "", fileErr
	}
	if _, err := tx.ExecContext(ctx, `UPDATE `+s.table("test_report")+` SET report_file=$2 WHERE id=$1`, reportID, fileName); err != nil {
		return "", err
	}
	if err := writeConfiguredConnectivity(ctx, tx, s.table("submission_row_with_config"), s.table("test_job"), s.table("test_report"), jobID); err != nil {
		return "", err
	}
	// 千万不要在这里写 resource.latest_test_report_id：
	// 该列由 A 线的控制快照统一维护（审批时明确写 NULL），读侧会把
	// 「列值」与「快照里的字段」逐项比对，单方面改列会让整条资源被判定不一致，
	// 表现为"模型从列表里消失"「详情记录不存在」（2026-11-19 实测）。
	// 报告的展示由 test_report 表按时间取最新即可。
	if err := tx.Commit(); err != nil {
		return "", err
	}
	s.SyncCompletedTestEvidence(ctx, done.ResourceID, done.JobID)
	return strconv.FormatInt(reportID, 10), nil
}

// SyncCompletedTestEvidence runs after the job or origin-row linkage commits, so
// either commit order can bind the same pair without holding job and resource locks together.
func (s *TestPlatformStore) SyncCompletedTestEvidence(ctx context.Context, resource, job string) {
	if s.state == nil {
		return
	}
	resourceID, resourceErr := parseID(resource)
	jobID, jobErr := parseID(job)
	if resourceErr != nil || jobErr != nil {
		return
	}
	syncCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := s.syncCompletedTestEvidence(syncCtx, resourceID, jobID); err != nil {
		log.Printf("test completion evidence sync: resource=%d job=%d: %v", resourceID, jobID, err)
	}
}

func (s *TestPlatformStore) syncCompletedTestEvidence(ctx context.Context, resourceID, jobID int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var actor string
	err = tx.QueryRowContext(ctx, `
SELECT j.created_by::text
FROM `+s.table("test_job")+` j
JOIN `+s.table("internal_staff")+` staff ON staff.id=j.created_by
WHERE j.id=$1 AND j.resource_id=$2 AND j.status='SUCCEEDED'
  AND j.request_payload->>'source'='INTERNAL'
  AND j.category IN ('baseline','comprehensive','protocolprobe','stress')
  AND EXISTS (SELECT 1 FROM `+s.table("operation_log")+` l
      WHERE l.entity_type='resource' AND l.entity_id=$2 AND l.action='RESOURCE_REVISION')`, jobID, resourceID).Scan(&actor)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	r, _, err := lockResourceUnderSupplier(ctx, tx, s.state, strconv.FormatInt(resourceID, 10))
	if err != nil {
		return err
	}
	job := strconv.FormatInt(jobID, 10)
	native := &NativeHandling{State: s.state}
	meta := supply.WriteMeta{ActorID: actor, Reason: "内部测试报告完成后自动同步测试证据", RequestID: "test-evidence-" + job}
	if _, err := native.syncAvailableEvidence(ctx, tx, meta, r, job); err != nil {
		return err
	}
	return tx.Commit()
}

// writeReportFiles 把报告正文落到本地目录，返回登记用的文件名。
// 写文件失败必须回滚整笔收口，否则页面会出现"有报告行但打不开"。
// WithObjects 挂上 COS：报告正文改写到对象存储（2026-12-09）。
// 报告目录在二进制同目录（bin/test-reports），每次部署替换 bin 都有丢失风险，所以优先上云。
func (s *TestPlatformStore) WithObjects(store *supplyfiles.COSObjectStore) *TestPlatformStore {
	if s != nil {
		s.objects = store
	}
	return s
}

func (s *TestPlatformStore) writeReportFiles(reportID int64, prefix, resourceID string, reportJSON, reportMD []byte) (string, error) {
	if s.objects != nil {
		// 一个报告一个目录：<prefix>/<resourceId>/<reportId>/<reportId>.json|.md
		base := prefix + "/" + resourceID + "/" + strconv.FormatInt(reportID, 10)
		jsonKey := base + "/" + strconv.FormatInt(reportID, 10) + ".json"
		if err := s.objects.Put(context.Background(), jsonKey, reportJSON, "application/json"); err != nil {
			return "", err
		}
		if len(reportMD) > 0 {
			mdKey := base + "/" + strconv.FormatInt(reportID, 10) + ".md"
			if err := s.objects.Put(context.Background(), mdKey, reportMD, "text/markdown; charset=utf-8"); err != nil {
				// JSON 已经写进去了：尽量回滚，避免"有半份报告"。
				_ = s.objects.Delete(context.Background(), jsonKey)
				return "", err
			}
		}
		return jsonKey, nil
	}
	if err := os.MkdirAll(s.reportDir, 0o750); err != nil {
		return "", err
	}
	jsonName := strconv.FormatInt(reportID, 10) + ".json"
	if err := os.WriteFile(filepath.Join(s.reportDir, jsonName), reportJSON, 0o640); err != nil {
		return "", err
	}
	if len(reportMD) > 0 {
		mdName := strconv.FormatInt(reportID, 10) + ".md"
		if err := os.WriteFile(filepath.Join(s.reportDir, mdName), reportMD, 0o640); err != nil {
			return "", err
		}
	}
	return jsonName, nil
}

// ClaimEvent 登记一次回调投递。event_id 是主键，冲突即"已处理过"。
func (s *TestPlatformStore) ClaimEvent(ctx context.Context, eventID, externalJobID string, payload []byte) (bool, error) {
	body := "{}"
	if len(payload) > 0 {
		if !json.Valid(payload) {
			return false, errors.New("test platform: callback payload is not valid json")
		}
		body = string(payload)
	}
	result, err := s.db.ExecContext(ctx, `INSERT INTO `+s.table("webhook_event")+`
(event_id, job_id, payload, received_at) VALUES ($1,$2,$3::jsonb,$4)
ON CONFLICT (event_id) DO NOTHING`, eventID, externalJobID, body, time.Now().UTC())
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	return affected > 0, nil
}

// JobByExternalID 按平台任务号取本地任务；不存在返回 ErrNotFound。
func (s *TestPlatformStore) JobByExternalID(ctx context.Context, externalJobID string) (*tpdomain.PendingJob, error) {
	var item tpdomain.PendingJob
	var category string
	err := s.db.QueryRowContext(ctx, `
SELECT id::text, resource_id::text, external_job_id, category, status, created_at
FROM `+s.table("test_job")+` WHERE external_job_id = $1 ORDER BY id DESC LIMIT 1`, externalJobID).
		Scan(&item.ID, &item.ResourceID, &item.ExternalJobID, &category, &item.Status, &item.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, tpdomain.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	item.Category = tpdomain.Category(category)
	return &item, nil
}

// outcomeValue 把可空十进制字符串转成可空 SQL 值。
func outcomeValue(value *string) any {
	if value == nil {
		return nil
	}
	return *value
}

// intOrNil 把可选整数转成可入库的值（nil 落 NULL）。
func intOrNil(value *int64) any {
	if value == nil {
		return nil
	}
	return *value
}

// errorRateValue 把「失败数 / 总请求数」算成 0..1 的比率，供 test_report.error_rate 使用。
// 缺任一字段就落 NULL —— 不要用 0 顶替"没数据"。
func errorRateValue(outcome tpdomain.Outcome) any {
	if outcome.SampleCount == nil || outcome.FailureCount == nil || *outcome.SampleCount <= 0 {
		return nil
	}
	failures := *outcome.FailureCount
	if failures < 0 {
		return nil
	}
	if failures > *outcome.SampleCount {
		failures = *outcome.SampleCount
	}
	return strconv.FormatFloat(float64(failures)/float64(*outcome.SampleCount), 'f', 4, 64)
}

// parseID 校验并转换正整数标识。
func parseID(raw string) (int64, error) {
	id, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || id <= 0 {
		return 0, mappingError("id must be a positive integer")
	}
	return id, nil
}

// ResourceTestTarget 是资源自身的测试目标配置（内部复测用，T-10）。
type ResourceTestTarget struct {
	StandardModelID string
	Region          string
	RowFingerprint  string
	Model           string
	BaseURL         string
	SealedAPIKey    string
	SupplierID      string
	SupplierName    string
	// OriginRowID 是资源对应的申报行（手工登记的资源为 0）。
	OriginRowID int64
	// Protocols 是该资源所挂配置组选中的接口协议（000087，任务 23）。
	// 内部补测必须按它拼 params.probes，否则供应商侧只勾了两条协议、
	// 内部补测却仍按平台默认探三条 —— 两边证据对不上（V7 验的就是这条）。
	Protocols []tpdomain.Protocol
	// TargetSource 标明这次测试目标取自哪一档（任务 21 §2.1）：
	//   ROW_SNAPSHOT       申报行快照 —— 与申报行 test_fingerprint 同源，成对证据可用
	//   CONFIG_GROUP       配置组当前值 —— 已同步回行，指纹与行一致
	//   OPERATOR_FALLBACK  平台自有账号（test_platform.internal_*）—— 规则 11 第三阶段「运营测试」，
	//                      指纹与申报行不同源，**成对证据会被判 invalid**，只能用于连通性判断
	TargetSource string
}

// 目标来源常量（见 ResourceTestTarget.TargetSource）。
const (
	TargetSourceRowSnapshot      = "ROW_SNAPSHOT"
	TargetSourceConfigGroup      = "CONFIG_GROUP"
	TargetSourceOperatorFallback = "OPERATOR_FALLBACK"
)

// ResourceTestConfig 读取资源上登记的测试目标；内部复测不要求人工再填一遍。
func (s *TestPlatformStore) ResourceTestConfig(ctx context.Context, resourceID string) (*ResourceTestTarget, error) {
	id, err := parseID(resourceID)
	if err != nil {
		return nil, supply.ErrNotFound
	}
	var target ResourceTestTarget
	err = s.db.QueryRowContext(ctx, `
SELECT r.supplier_model_name, COALESCE(r.test_base_url,''), COALESCE(r.test_api_key_enc,''),
       r.supplier_id::text, sp.name
FROM `+s.table("resource")+` r
JOIN `+s.table("supplier")+` sp ON sp.id = r.supplier_id
WHERE r.id = $1`, id).
		Scan(&target.Model, &target.BaseURL, &target.SealedAPIKey, &target.SupplierID, &target.SupplierName)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, supply.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &target, nil
}

func atoi64(raw string) int64 {
	value, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil {
		return 0
	}
	return value
}

// WithStressMinSuccessRate 注入压测通过阈值（来自配置 test_platform.stress_min_success_rate）。
func (s *TestPlatformStore) WithStressMinSuccessRate(rate float64) *TestPlatformStore {
	if s != nil && rate > 0 && rate < 1 {
		s.stressMinSuccessRate = rate
	}
	return s
}

// stressThreshold 返回阈值：未注入时用 0.995。
func (s *TestPlatformStore) stressThreshold() float64 {
	if s != nil && s.stressMinSuccessRate > 0 && s.stressMinSuccessRate < 1 {
		return s.stressMinSuccessRate
	}
	return 0.995
}

// WithResourceState 注入 A 线资源状态存储（控制快照的唯一写入口）。
// 未注入时不做任何状态迁移 —— 宁可少一次迁移，也不能绕过快照去改列。
func (s *TestPlatformStore) WithResourceState(state *ResourceStateStore) *TestPlatformStore {
	if s == nil {
		return nil
	}
	s.state = state
	return s
}

// markTested 把「连通性测试通过」的资源从 PENDING_TEST 推到 PENDING_ACCESS。
//
// 为什么必须走 state.updateWithContext：resource.state 是控制快照的投影，
// 只改列不写快照（2026-11-23 那版就是这么做的）会让 `resource_read` 判
// 「列 vs 快照不一致」并整条资源 409，用户看到「资源数据不完整」。
// 这里由测试任务的发起人（test_job.created_by）作为 actor，写一条 MARK_TESTED 审计。
//
// 失败策略：资源没有控制快照（如旧测试临时资源）时不阻断任务收口，跳过迁移即可。
func (s *TestPlatformStore) markTested(ctx context.Context, tx *sql.Tx, resourceID, jobID int64) error {
	if s.state == nil || resourceID <= 0 || jobID <= 0 {
		return nil
	}
	// 判据（2026-12-09 产品口径）：**压测按有效成功率，不再采信平台 pressure_passed**。
	//
	// 平台对压测的 pressure_passed 是"综合判定"，含 RPS 是否达到目标；我们的业务口径
	// 不卡 RPS（资源 #190 成功率 100%、因 RPS 6.72<10 被判 false，卡在了待测试）。
	// 所以压测任务改用 availability >= 阈值判定；连通性等其它类别仍看 verdict。
	var category, verdict string
	var actor sql.NullInt64
	var availability sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT lower(coalesce(j.category,'')), lower(coalesce(j.verdict,'')), j.created_by,
       (SELECT r.availability::text FROM `+s.table("test_report")+` r WHERE r.test_job_id = j.id ORDER BY r.id DESC LIMIT 1)
FROM `+s.table("test_job")+` j WHERE j.id=$1 AND j.request_payload->>'source' IS DISTINCT FROM 'ACCESS_LINE_DRAFT'`, jobID).Scan(&category, &verdict, &actor, &availability); err != nil {
		return nil
	}
	available := ""
	if availability.Valid {
		available = availability.String
	}
	if !s.testPassed(category, verdict, available) || !actor.Valid || actor.Int64 <= 0 {
		return nil
	}
	resourceKey := strconv.FormatInt(resourceID, 10)
	// 先分辨两种"读不出控制快照"：
	//   ① 这条资源压根没有 RESOURCE_REVISION 快照（申报期临时资源、手工登记货源）→ 跳过，正确；
	//   ② 有快照但读回来与列不一致 → 这是**真问题**，必须抛出来，别吞。
	// 2026-12-09：原来一律 return nil，把 reparse 的失败吞成"状态推进 0 条"，
	// 排查时只看到上层那句误导性的 ErrReadContract 文案，绕了一大圈。
	var hasSnapshot bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (
  SELECT 1 FROM `+s.table("operation_log")+`
   WHERE entity_type='resource' AND entity_id=$1 AND action='RESOURCE_REVISION')`, resourceID).Scan(&hasSnapshot); err != nil {
		return err
	}
	if !hasSnapshot {
		return nil
	}
	r, err := s.state.ForUpdate(ctx, tx, resourceKey)
	if err != nil {
		return err
	}
	if r.State != "PENDING_TEST" || r.EverAdmitted {
		return nil
	}
	after := *r
	after.State = "PENDING_ACCESS"
	if after.Revision == math.MaxInt64 {
		return nil
	}
	after.Revision++
	after.UpdatedAt = time.Now().UTC().Truncate(time.Microsecond)
	meta := supply.WriteMeta{
		ActorID:   strconv.FormatInt(actor.Int64, 10),
		Reason:    "测试平台连通性通过，资源进入已测试状态",
		RequestID: "test-job-" + strconv.FormatInt(jobID, 10),
	}
	_, err = s.state.updateWithContext(ctx, tx, &after, r.Revision, meta, "MARK_TESTED", resourceWriteContext{})
	return err
}

// ReevaluateStressState 按**当前**判定口径重新评估某条压测任务能否推进资源状态。
//
// 场景（2026-12-09）：判定口径从"平台的 pressure_passed"改成"有效成功率"之后，
// 已经终态的历史任务不会自己重算；这个入口让 reparse-reports 在回填数据后
// 用同一套逻辑再跑一次状态推进（走控制快照，不是直接 UPDATE 列）。
//
// 返回 (advanced, err)：advanced=true 表示这次确实把资源推到了 PENDING_ACCESS。
func (s *TestPlatformStore) ReevaluateStressState(ctx context.Context, jobID int64) (bool, error) {
	if s == nil || s.db == nil || s.state == nil || jobID <= 0 {
		return false, nil
	}
	var resourceID int64
	if err := s.db.QueryRowContext(ctx, `SELECT resource_id FROM `+s.table("test_job")+` WHERE id=$1`, jobID).Scan(&resourceID); err != nil {
		return false, err
	}
	before, err := s.currentState(ctx, resourceID)
	if err != nil {
		return false, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := s.markTested(ctx, tx, resourceID, jobID); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	after, err := s.currentState(ctx, resourceID)
	if err != nil {
		return false, nil
	}
	return before != "" && after != "" && before != after, nil
}

// currentState 读资源当前状态（读不到时返回空串，表示"没有控制快照"）。
func (s *TestPlatformStore) currentState(ctx context.Context, resourceID int64) (string, error) {
	var state string
	err := s.db.QueryRowContext(ctx, `SELECT state FROM public.resource WHERE id=$1`, resourceID).Scan(&state)
	if err != nil {
		return "", err
	}
	return state, nil
}

// testPassed 是"这条测试任务能否让资源从 PENDING_TEST 进入 PENDING_ACCESS"的唯一判定。
//
// 口径（2026-12-09 产品决策）：
//   - 压测（stress）：**只看有效成功率** availability >= 阈值（默认 0.995）。
//     平台的 pressure_passed 是含 RPS 目标的综合判定，我们的业务不卡 RPS，故不采用。
//     没有成功率（NULL/解析失败）→ 不通过（红线：没有依据不能当通过）。
//   - 其它类别（连通性等）：仍以 verdict=pass / pass_with_warnings 为准。
func (s *TestPlatformStore) testPassed(category, verdict, availability string) bool {
	if strings.EqualFold(strings.TrimSpace(category), "stress") {
		rate, err := strconv.ParseFloat(strings.TrimSpace(availability), 64)
		if err != nil {
			return false
		}
		return rate >= s.stressThreshold()
	}
	normalized := strings.ToLower(strings.TrimSpace(verdict))
	return normalized == "pass" || normalized == "pass_with_warnings"
}

// PendingStressJobs 列出"有成功率但资源还停在待测试"的压测任务，供口径变更后的批量重算。
//
// 只挑 stress 类别、报告里 availability 非空、资源 state=PENDING_TEST 的任务；
// 这正是"判定口径变了但历史数据还没跟上"的那批。
func (s *TestPlatformStore) PendingStressJobs(ctx context.Context, limit int) ([]int64, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	if limit <= 0 {
		limit = 200
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT DISTINCT j.id
  FROM `+s.table("test_job")+` j
  JOIN `+s.table("test_report")+` r ON r.test_job_id = j.id
  JOIN public.resource res ON res.id = j.resource_id
 WHERE lower(j.category) = 'stress'
   AND r.availability IS NOT NULL
   AND res.state = 'PENDING_TEST'
 ORDER BY j.id DESC
 LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var jobs []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		jobs = append(jobs, id)
	}
	return jobs, rows.Err()
}
