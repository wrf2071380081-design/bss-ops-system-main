package supplypg

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"model_bss/internal/domain/supply"
	tpdomain "model_bss/internal/domain/testplatform"
)

// SubmissionStore 是供应商申报（草稿/提交/撤回）的持久化层。
//
// 隔离纪律：所有查询都带 supplier_id 条件——供应商门户不挂 RequirePerm，
// 越权防护只能落在 SQL 上（见交接文档「约定与坑」）。
type SubmissionStore struct {
	db     *sql.DB
	schema string
}

// SubmissionHeader 是申报单头。
type SubmissionHeader struct {
	ID            int64
	SubmissionNo  string
	SubmitterName string
	SupplierID    int64
	Kind          string
	Region        string
	Status        string
	Reason        string
	Revision      int64
	CreatedAt     time.Time
	UpdatedAt     time.Time
	SubmittedAt   *time.Time
}

// SubmissionRowRecord 是申报行及其测试产物（只读投影）。
type SubmissionRowRecord struct {
	ID                int64
	StandardModelID   int64
	StandardModelName string
	OfficialID        string
	SupplierModelName string
	Coefficient       string
	TestBaseURL       string
	RowStatus         string
	// ParticipateTest 是压力测试勾选（原型「压力测试」列）。
	ParticipateTest bool
	Company         string
	ModelType       string
	// 连通（baseline）与压力（stress）分开存放，互不覆盖。
	TestFingerprint     string
	ConnectivityStatus  *string
	ConnectivityVerdict *string
	ConnectionMS        *string
	StressStatus        *string
	StressVerdict       *string
	RPS                 *string
	TPS                 *string
	// Stale 表示该测试目标的指纹与发单时不一致（改了地址/Key/模型）→ 结果不可用。
	ConnectivityStale bool
	StressStale       bool
	// 提交时的连通性探测结果（000071）：PASS / FAIL / 空=未探测。
	// 与上面的 ConnectivityStatus（平台测试任务）是两件事：那个是"真跑过"，
	// 这个是"提交那一刻地址和 Key 通不通"。
	ProbeStatus string
	ProbeNote   string
	// 平台报告 id（供应商「已有报告」列用）：来自 test_report 最新一条。
	ConnectivityReportID *int64
	StressReportID       *int64
	// 按门类分开的目标指纹（000075）
	ConnectivityFingerprint string
	StressFingerprint       string
	// 平台中止原因（job FAILED 时才有）
	ConnectivityFailure string
	StressFailure       string
	// 申报行上的连通性结论（数据库字段，最终权威）
	RowConnectivityStatus string
	RowConnectivityNote   string
	// ResourceID 是该行指向的已接入资源（改价/上下架申请有值；模型新增审批前为 0）。
	ResourceID int64
	// 审批决定（供应商侧展示用）：PENDING / APPROVED / REJECTED。
	Decision      string
	DecidedAt     *time.Time
	DecidedByName string
	// 发单时测试平台记录的指纹（000046 起用于按当前配置组重算「是否失效」）。
	ConnectivityJobFingerprint string
	StressJobFingerprint       string
	// TestConfigGroupID / Name / Enabled 是该行挂的准入配置组（000052）。
	// 门槛按「组」校验、前端按组展示、发单按组取凭据，都靠这三个字段。
	TestConfigGroupID      *int64
	TestConfigGroupName    string
	TestConfigGroupEnabled bool
}

// ApplyConfigGroup 用**该行所挂配置组**的当前凭据重算「结果是否失效」，并同步展示用地址。
//
// 为什么不在 SQL 里做：指纹是 `tpdomain.TargetFingerprint` 算的 sha256，
// 分隔符 `\x00`、大小写与尾部 `/` 的规整规则在 SQL 里复刻迟早漂移，只能放 Go 侧。
//
// group 为 nil（该行没挂组 / 组已被物理删除）时**什么都不改**：退化成按行快照判定，
// 历史数据不会因为「查不到组」被一片判红。
//
// 换组为什么天然失效：RefreshRowSnapshot/保存时会把**新组**的 URL/Key 写进行快照，
// 指纹随之变化；这里用当前组重算指纹与发单时记录的指纹比较，不等即 stale。
func (r *SubmissionRowRecord) ApplyConfigGroup(group *TestConfigGroupCredential) {
	var cred *SupplierTestCredential
	if group != nil {
		cred = &SupplierTestCredential{BaseURL: group.BaseURL, APIKey: group.APIKey}
	}
	baseURL, apiKey := CredentialForTest(cred)
	if r == nil || strings.TrimSpace(baseURL) == "" {
		return
	}
	// 协议选择（000087）也参与指纹：改了勾选或路径，目标就变了，旧结果必须失效。
	// 这里用**组当前值**算，而发单时用的是组当时的协议——两者不等即 stale，
	// 与「改 URL/Key 就失效」同一套机制，不新造状态。
	signature := tpdomain.ProtocolSignature(group.Protocols)
	current := tpdomain.TargetFingerprint(r.StandardModelID, r.SupplierModelName, baseURL, apiKey, signature)
	r.TestBaseURL = baseURL
	staleAgainst := func(jobFingerprint string) bool {
		// 老任务可能没记录指纹：只有两边都有值且不等才算失效，不做无依据的误判。
		if jobFingerprint == "" {
			return false
		}
		return current != jobFingerprint
	}
	r.ConnectivityStale = staleAgainst(r.ConnectivityJobFingerprint)
	r.StressStale = staleAgainst(r.StressJobFingerprint)
	// 判成失效时把参与指纹的字段打出来，否则只能靠猜：
	// 「跑成功了却显示已失效」通常是发单与判定取到了不同的 URL/Key/模型名/协议。
	if r.ConnectivityStale {
		log.Printf("test stale: row=%d model=%d/%s base=%s proto=%s job_fp=%s cur_fp=%s",
			r.ID, r.StandardModelID, r.SupplierModelName, baseURL, signature, r.ConnectivityJobFingerprint, current)
	}
}

// SubmissionRowInput 是写入用的行。
type SubmissionRowInput struct {
	// ID > 0 表示更新已有行（保留 test_job_id / resource_id 等测试产物），0 表示新增。
	ID                int64
	StandardModelID   int64
	SupplierModelName string
	Coefficient       string
	TestBaseURL       string
	SealedAPIKey      string
	// TestConfigGroupID 是该行挂的准入配置组（000052，必填）。
	TestConfigGroupID int64
	// ResourceID 是「针对已接入资源」的申请（改价 / 下架 / 上架）所指向的资源。
	// 模型新增的竞态正相反：资源要到审批通过才建，所以这里是 0，落库写 NULL。
	ResourceID int64
	// ParticipateTest 表示该行参与压力测试。
	ParticipateTest bool
}

// SubmissionModelOption 是申报可选标准模型。
type SubmissionModelOption struct {
	ID         int64
	Name       string
	OfficialID string
	Company    string
}

// NewSubmissionStore 构造存储。
func NewSubmissionStore(db *sql.DB, schema string) (*SubmissionStore, error) {
	if db == nil || !modelSchemaName.MatchString(schema) {
		return nil, mappingError("submission store")
	}
	return &SubmissionStore{db: db, schema: schema}, nil
}

func (s *SubmissionStore) table(name string) string { return s.schema + "." + name }

// SubmissionFilter 是申报列表的筛选条件（对应原型 6 维筛选）。
//
// 2026-10-27 起每个维度都是**多选**：原型筛选项是一列勾选框，
// 勾几个就查几个，所以这里用切片而不是单个字符串，SQL 走 IN。
type SubmissionFilter struct {
	Status    []string
	Kind      []string
	Company   []string
	ModelType []string
	Region    []string
	Submitter []string
}

// Page 按供应商分页列出申报单（新的在前）。
func (s *SubmissionStore) Page(ctx context.Context, supplierID int64, f SubmissionFilter, page, size int) ([]SubmissionHeader, int64, error) {
	where := []string{"supplier_id = $1"}
	args := []any{supplierID}
	// addIn 把一列值拼成 IN (...)；空值/空切片视为「不限」。
	addIn := func(column string, values []string) {
		cleaned := cleanFilterValues(values)
		if len(cleaned) == 0 {
			return
		}
		placeholders := make([]string, 0, len(cleaned))
		for _, value := range cleaned {
			args = append(args, value)
			placeholders = append(placeholders, "$"+itoa(len(args)))
		}
		where = append(where, column+" IN ("+strings.Join(placeholders, ",")+")")
	}
	addIn("status", f.Status)
	addIn("kind", f.Kind)
	addIn("region", f.Region)
	addIn("submitter_name", f.Submitter)
	// 模型公司/类型挂在行上，用 EXISTS 过滤，避免 JOIN 造成重复行。
	addInRow := func(modelColumn string, values []string) {
		cleaned := cleanFilterValues(values)
		if len(cleaned) == 0 {
			return
		}
		placeholders := make([]string, 0, len(cleaned))
		for _, value := range cleaned {
			args = append(args, value)
			placeholders = append(placeholders, "$"+itoa(len(args)))
		}
		where = append(where, `EXISTS (SELECT 1 FROM `+s.table("submission_row")+` r JOIN `+s.table("standard_model")+` m ON m.id = r.standard_model_id WHERE r.submission_id = `+s.table("submission")+`.id AND m.`+modelColumn+` IN (`+strings.Join(placeholders, ",")+`))`)
	}
	addInRow("company", f.Company)
	addInRow("model_type", f.ModelType)
	clause := strings.Join(where, " AND ")

	var total int64
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM `+s.table("submission")+` WHERE `+clause, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	query := `SELECT id, COALESCE(submission_no,''), COALESCE(submitter_name,''), supplier_id, kind, region, status, COALESCE(reason,''), revision, created_at, updated_at, submitted_at
FROM ` + s.table("submission") + ` WHERE ` + clause + `
ORDER BY created_at DESC, id DESC LIMIT $` + itoa(len(args)+1) + ` OFFSET $` + itoa(len(args)+2)
	args = append(args, size, (page-1)*size)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rows.Close() }()
	list := make([]SubmissionHeader, 0, size)
	for rows.Next() {
		var item SubmissionHeader
		var submitted sql.NullTime
		if err := rows.Scan(&item.ID, &item.SubmissionNo, &item.SubmitterName, &item.SupplierID, &item.Kind, &item.Region, &item.Status, &item.Reason,
			&item.Revision, &item.CreatedAt, &item.UpdatedAt, &submitted); err != nil {
			return nil, 0, err
		}
		if submitted.Valid {
			item.SubmittedAt = &submitted.Time
		}
		list = append(list, item)
	}
	return list, total, rows.Err()
}

// Get 取单张申报单（限定供应商）。
func (s *SubmissionStore) Get(ctx context.Context, supplierID, id int64) (*SubmissionHeader, error) {
	var item SubmissionHeader
	var submitted sql.NullTime
	err := s.db.QueryRowContext(ctx, `SELECT id, COALESCE(submission_no,''), COALESCE(submitter_name,''), supplier_id, kind, region, status, COALESCE(reason,''), revision,
created_at, updated_at, submitted_at FROM `+s.table("submission")+` WHERE id=$1 AND supplier_id=$2`, id, supplierID).
		Scan(&item.ID, &item.SubmissionNo, &item.SubmitterName, &item.SupplierID, &item.Kind, &item.Region, &item.Status, &item.Reason,
			&item.Revision, &item.CreatedAt, &item.UpdatedAt, &submitted)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, supply.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if submitted.Valid {
		item.SubmittedAt = &submitted.Time
	}
	return &item, nil
}

// Rows 批量取多张申报单的行（避免列表页 N+1）。
func (s *SubmissionStore) Rows(ctx context.Context, submissionIDs []int64) (map[int64][]SubmissionRowRecord, error) {
	result := map[int64][]SubmissionRowRecord{}
	if len(submissionIDs) == 0 {
		return result, nil
	}
	placeholders := make([]string, 0, len(submissionIDs))
	args := make([]any, 0, len(submissionIDs))
	for i, id := range submissionIDs {
		args = append(args, id)
		placeholders = append(placeholders, "$"+itoa(i+1))
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT r.submission_id, r.id, r.standard_model_id, m.name, COALESCE(m.official_id,''), r.supplier_model_name,
       r.coefficient::text, COALESCE(r.test_base_url,''), r.row_status, r.participate_test,
       COALESCE(m.company,''), COALESCE(m.model_type,''),
       r.test_fingerprint, cj.status, crep.id, crep.verdict, crep.connection_ms::text, cj.target_fingerprint, COALESCE(cj.failure_reason,''),
       sj.status, srep.id, srep.verdict, srep.rps::text, srep.tps::text, sj.target_fingerprint, COALESCE(sj.failure_reason,''),
       r.test_config_group_id, COALESCE(g.name,''), COALESCE(g.enabled, false),
       COALESCE(r.connectivity_fingerprint,''), COALESCE(r.stress_fingerprint,''),
       COALESCE(r.connectivity_status,''), COALESCE(r.connectivity_note,''),
       COALESCE(r.resource_id,0)
FROM `+s.table("submission_row")+` r
JOIN `+s.table("standard_model")+` m ON m.id = r.standard_model_id
LEFT JOIN `+s.table("test_job")+` cj ON cj.id = r.test_job_id
LEFT JOIN LATERAL (
  SELECT id, verdict, connection_ms FROM `+s.table("test_report")+`
  WHERE test_job_id = cj.id ORDER BY id DESC LIMIT 1
) crep ON TRUE
LEFT JOIN `+s.table("test_job")+` sj ON sj.id = r.stress_job_id
LEFT JOIN LATERAL (
  SELECT id, verdict, rps, tps FROM `+s.table("test_report")+`
  WHERE test_job_id = sj.id ORDER BY id DESC LIMIT 1
) srep ON TRUE
LEFT JOIN `+s.table("supplier_test_config_group")+` g ON g.id = r.test_config_group_id
WHERE r.submission_id IN (`+strings.Join(placeholders, ",")+`)
ORDER BY r.submission_id, r.id`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var submissionID int64
		var item SubmissionRowRecord
		var connStatus, connVerdict, conn, stressStatus, stressVerdict, rps, tps sql.NullString
		var rowFP, connFP, stressFP sql.NullString
		var connRepoID, stressReportID sql.NullInt64
		var groupID sql.NullInt64
		if err := rows.Scan(&submissionID, &item.ID, &item.StandardModelID, &item.StandardModelName, &item.OfficialID,
			&item.SupplierModelName, &item.Coefficient, &item.TestBaseURL, &item.RowStatus,
			&item.ParticipateTest, &item.Company, &item.ModelType,
			&rowFP, &connStatus, &connRepoID, &connVerdict, &conn, &connFP, &item.ConnectivityFailure,
			&stressStatus, &stressReportID, &stressVerdict, &rps, &tps, &stressFP, &item.StressFailure,
			&groupID, &item.TestConfigGroupName, &item.TestConfigGroupEnabled,
			&item.ConnectivityFingerprint, &item.StressFingerprint,
			&item.RowConnectivityStatus, &item.RowConnectivityNote, &item.ResourceID); err != nil {
			return nil, err
		}
		if groupID.Valid {
			value := groupID.Int64
			item.TestConfigGroupID = &value
		}
		item.TestFingerprint = rowFP.String
		fingerprintChanged := func(jobFP sql.NullString) bool {
			// 老数据可能没有指纹：只有两者都存在且不等才算失效，不做无依据的误判。
			return rowFP.Valid && jobFP.Valid && rowFP.String != jobFP.String
		}
		item.ConnectivityStale = fingerprintChanged(connFP)
		item.StressStale = fingerprintChanged(stressFP)
		item.ConnectivityJobFingerprint = connFP.String
		item.StressJobFingerprint = stressFP.String
		if connRepoID.Valid {
			item.ConnectivityReportID = &connRepoID.Int64
		}
		if stressReportID.Valid {
			item.StressReportID = &stressReportID.Int64
		}
		item.ConnectivityStatus = nullableString(connStatus)
		item.ConnectivityVerdict = nullableString(connVerdict)
		item.ConnectionMS = nullableString(conn)
		item.StressStatus = nullableString(stressStatus)
		item.StressVerdict = nullableString(stressVerdict)
		item.RPS = nullableString(rps)
		item.TPS = nullableString(tps)
		result[submissionID] = append(result[submissionID], item)
	}
	return result, rows.Err()
}

// cleanFilterValues 去掉空白并去重，保持传入顺序（SQL 里顺序不影响结果，只影响日志可读性）。
func cleanFilterValues(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	cleaned := make([]string, 0, len(values))
	for _, value := range values {
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		cleaned = append(cleaned, trimmed)
	}
	return cleaned
}

// writeSubmissionSnapshot 写申报的商务口径快照（迁移 000084 的 submission.snapshot）。
//
// 只留痕，不参与任何金额/门禁判断：
//   - subject_currency：供应商主体结算币种（supplier.settlement_currency）
//   - model_currency  ：模型计价币种，由本次申报的平台区域决定（CN→CNY / OVERSEAS→USD）
//   - tax_rate        ：供应商主体税率；库里 NULL 与 0 严格区分（null 表示未登记）
func writeSubmissionSnapshot(ctx context.Context, tx *sql.Tx, table, supplierTable string, submissionID, supplierID int64, region string) error {
	var subjectAttribute, settlementCurrency, taxRate string
	err := tx.QueryRowContext(ctx, `SELECT COALESCE(subject_attribute, ''), COALESCE(settlement_currency, ''),
       COALESCE(tax_rate::text, '')
  FROM `+supplierTable+` WHERE id = $1`, supplierID).Scan(&subjectAttribute, &settlementCurrency, &taxRate)
	if errors.Is(err, sql.ErrNoRows) {
		// 供应商不存在属于调用方参数问题，按依赖不可用上报（上层有对应 404/400 文案）。
		return supply.ErrNotFound
	}
	if err != nil {
		return err
	}
	modelCurrency := ""
	switch strings.ToUpper(strings.TrimSpace(region)) {
	case "CN":
		modelCurrency = "CNY"
	case "OVERSEAS":
		modelCurrency = "USD"
	}
	snapshot := map[string]any{
		"subject_currency":  settlementCurrency,
		"model_currency":    modelCurrency,
		"subject_attribute": subjectAttribute,
	}
	if taxRate == "" {
		snapshot["tax_rate"] = nil
	} else {
		snapshot["tax_rate"] = taxRate
	}
	payload, err := json.Marshal(snapshot)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE `+table+` SET snapshot = $2::jsonb WHERE id = $1`, submissionID, string(payload)); err != nil {
		return err
	}
	return nil
}

// CreateDraft 新建草稿（含行）。region 由调用方按供应商主体取。
func (s *SubmissionStore) CreateDraft(ctx context.Context, supplierID int64, kind, region, reason string, rows []SubmissionRowInput) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	var id int64
	if err := tx.QueryRowContext(ctx, `INSERT INTO `+s.table("submission")+`
(supplier_id, kind, region, status, reason, revision, created_at, updated_at)
VALUES ($1,$2,$3,'DRAFT',$4,1,now(),now()) RETURNING id`, supplierID, kind, region, reason).Scan(&id); err != nil {
		return 0, err
	}
	// 商务口径快照（迁移 000084）：主体币种 / 模型计价币种 / 税率，只留痕不参与计算。
	// 主体口径从 supplier 主行取；模型计价币种由本次申报的平台区域决定。
	if err := writeSubmissionSnapshot(ctx, tx, s.table("submission"), s.table("supplier"), id, supplierID, region); err != nil {
		return 0, err
	}
	if err := insertRows(ctx, tx, s.table("submission_row"), s.table("supplier_test_config_group"), id, rows); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return id, nil
}

// editableStatuses 是允许直接编辑的申报状态。
// 含 REJECTED / WITHDRAWN / PENDING_TEST：原型「修改重提」就是原地编辑再提交，不另开接口。
var editableStatuses = []string{"DRAFT", "REJECTED", "WITHDRAWN", "PENDING_TEST"}

// UpdateDraft 保存草稿（乐观锁）。返回新 revision；冲突返回 supply.ErrRevisionConflict。
func (s *SubmissionStore) UpdateDraft(ctx context.Context, supplierID, id, expectedRevision int64, reason string, rows []SubmissionRowInput) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	var revision int64
	err = tx.QueryRowContext(ctx, `UPDATE `+s.table("submission")+`
SET reason=$1, revision=revision+1, updated_at=now()
WHERE id=$2 AND supplier_id=$3 AND status = ANY($5) AND revision=$4 RETURNING revision`,
		reason, id, supplierID, expectedRevision, editableStatuses).Scan(&revision)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, supply.ErrRevisionConflict
	}
	if err != nil {
		return 0, err
	}
	if err := s.ensureTargetsStableWhileTesting(ctx, tx, s.table("submission_row"), id, rows); err != nil {
		return 0, err
	}
	if err := syncRows(ctx, tx, s.table("submission_row"), s.table("supplier_test_config_group"), id, rows); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return revision, nil
}

// runningTestRows 数「本单还有多少行挂着排队/运行中的测试任务」。
func (s *SubmissionStore) runningTestRows(ctx context.Context, q rowQuerier, submissionID int64) (int, error) {
	var running int
	err := q.QueryRowContext(ctx, `
SELECT count(*) FROM `+s.table("submission_row")+` r
JOIN `+s.table("test_job")+` j ON j.id = r.test_job_id OR j.id = r.stress_job_id
WHERE r.submission_id = $1 AND j.status IN ('QUEUED','RUNNING')`, submissionID).Scan(&running)
	return running, err
}

// ensureNoRunningTests 是测试期写锁（T-21）：
// 还有任务排队/运行时，不允许改测试目标或撤回，否则结果落库后立刻失效、白跑一轮。
func (s *SubmissionStore) ensureNoRunningTests(ctx context.Context, q rowQuerier, submissionID int64) error {
	running, err := s.runningTestRows(ctx, q, submissionID)
	if err != nil {
		return err
	}
	if running > 0 {
		return supply.ErrTestInProgress
	}
	return nil
}

// storedTarget 是行上「谁在被测」的那两列，用于和本次提交做比对。
type storedTarget struct {
	standardModelID   int64
	supplierModelName string
}

// ensureTargetsStableWhileTesting 是测试期写锁的精确版。
//
// 原来 UpdateDraft 直接调 ensureNoRunningTests：只要还有测试在跑，整张草稿一行都不许存。
// 后果是供应商刚点完「发起测试」的那几分钟里，连「压力测试」的勾选都保存不了
// → 服务端读到的还是 participate_test=false → 压测永远补不上（2026-10-28 实测）。
//
// 运行中的测试只对「谁在被测」敏感：换了标准模型或接口模型 ID，结果就会落在
// 一条已经变过的行上；增删行同理。只改勾选、系数、说明则放行。
//
// 为什么不比 base_url / api_key：000046 之后这两列来自**主体凭据**，供应商改凭据
// 走的是 /supplier/test-credential（不经过这里）；而且 demo 目标会在行上落一个
// 占位 Key（demo-key），和凭据里的原值天然不相等——按列比会误判成"改了目标"，
// 实测就是这么把勾选卡住的。凭据真变了，由 ApplyCredential 把旧结果判失效兜底。
func (s *SubmissionStore) ensureTargetsStableWhileTesting(ctx context.Context, tx *sql.Tx, table string, submissionID int64, rows []SubmissionRowInput) error {
	running, err := s.runningTestRows(ctx, tx, submissionID)
	if err != nil || running == 0 {
		return err
	}
	result, err := tx.QueryContext(ctx, `
SELECT id, standard_model_id, supplier_model_name
FROM `+table+` WHERE submission_id=$1`, submissionID)
	if err != nil {
		return err
	}
	defer func() { _ = result.Close() }()
	stored := make(map[int64]storedTarget, len(rows))
	for result.Next() {
		var id int64
		var item storedTarget
		if err := result.Scan(&id, &item.standardModelID, &item.supplierModelName); err != nil {
			return err
		}
		stored[id] = item
	}
	if err := result.Err(); err != nil {
		return err
	}
	for _, row := range rows {
		old, ok := stored[row.ID]
		if !ok {
			return supply.ErrTestInProgress // 新增行，或这行不属于本单
		}
		if old.standardModelID != row.StandardModelID || old.supplierModelName != row.SupplierModelName {
			return supply.ErrTestInProgress
		}
		delete(stored, row.ID)
	}
	if len(stored) > 0 {
		return supply.ErrTestInProgress // 删行
	}
	return nil
}

// Transition 做状态流转（乐观锁）。fromStatuses 为空表示不限来源状态。
func (s *SubmissionStore) Transition(ctx context.Context, supplierID, id, expectedRevision int64, fromStatuses []string, to string, markSubmitted bool, submitterName string, submitterAccountID int64) (int64, error) {
	args := []any{to, id, supplierID, expectedRevision}
	clause := "id=$2 AND supplier_id=$3 AND revision=$4"
	if to == "WITHDRAWN" {
		// 测试期写锁：还在跑的时候撤回，结果会落在一条已撤回的单子上。
		if err := s.ensureNoRunningTests(ctx, s.db, id); err != nil {
			return 0, err
		}
	}
	if len(fromStatuses) > 0 {
		placeholders := make([]string, 0, len(fromStatuses))
		for _, status := range fromStatuses {
			args = append(args, status)
			placeholders = append(placeholders, "$"+itoa(len(args)))
		}
		clause += " AND status IN (" + strings.Join(placeholders, ",") + ")"
	}
	if markSubmitted {
		clause += " AND EXISTS (SELECT 1 FROM " + s.table("submission_row") + " r WHERE r.submission_id = " + s.table("submission") + ".id)"
	}
	var revision int64
	query := `UPDATE ` + s.table("submission") + ` SET status=$1, revision=revision+1, updated_at=now()`
	if markSubmitted {
		query += `, submitted_at=now(), submitter_name=NULLIF($` + itoa(len(args)+1) + `,''), submitter_account_id=NULLIF($` + itoa(len(args)+2) + `,0)`
		args = append(args, strings.TrimSpace(submitterName), submitterAccountID)
	}
	query += ` WHERE ` + clause + ` RETURNING revision`
	err := s.db.QueryRowContext(ctx, query, args...).Scan(&revision)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, supply.ErrRevisionConflict
	}
	if err != nil {
		return 0, err
	}
	return revision, nil
}

// CompleteStateRow 把一条「上下架申请」的行置为已完成，并在整单办完时收口流程。
//
// 为什么收口动作放在仓储：审批已经建了 onboarding_flow + CONFIG 节点（办理人=执行人），
// 上下架申请的"办完"就是这一行执行完；只有全部行都办完才算本批办结（与模型新增的
// NativeHandling.complete 同一口径），否则办理待办会一直挂在收件箱里。
//
// 返回剩余未完成行数（>0 表示本批还有别的资源要办）。
func (s *SubmissionStore) CompleteStateRow(ctx context.Context, submissionID, rowID, actorID int64, requestID, note string) (int, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	// 只认本单的行；已驳回的行不参与办理。
	res, err := tx.ExecContext(ctx, `UPDATE `+s.table("submission_row")+`
   SET row_status='COMPLETED'
 WHERE id=$1 AND submission_id=$2 AND row_status NOT IN ('COMPLETED','CANCELED') AND decision <> 'REJECTED'`, rowID, submissionID)
	if err != nil {
		return 0, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return 0, supply.ErrRevisionConflict
	}
	var remaining int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM `+s.table("submission_row")+`
 WHERE submission_id=$1 AND row_status NOT IN ('COMPLETED','CANCELED') AND decision <> 'REJECTED'`, submissionID).Scan(&remaining); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO `+s.table("operation_log")+`
(entity_type, entity_id, action, operator_id, operator_name_snapshot, "after", reason, request_id, created_at)
VALUES ('submission', $1, 'STATE_CHANGE', $2, (SELECT name FROM `+s.table("internal_staff")+` WHERE id=$2), $3::jsonb, $4, NULLIF($5,''), now())`,
		submissionID, actorID, fmt.Sprintf(`{"row_id":%d,"status":"COMPLETED","remaining":%d}`, rowID, remaining),
		note, requestID); err != nil {
		return 0, err
	}
	if remaining > 0 {
		return remaining, tx.Commit()
	}
	if _, err := tx.ExecContext(ctx, `UPDATE `+s.table("submission")+`
   SET status='COMPLETED', completed_at=now(), revision=revision+1, updated_at=now()
 WHERE id=$1 AND status='PROCESSING'`, submissionID); err != nil {
		return 0, err
	}
	// 本批的办理流程：审批时写入 operation_log 的 flow_id 是唯一权威来源
	// （resource.flow_id 是「最近一批」的指针，多批并行时会指错）。
	var flowID int64
	err = tx.QueryRowContext(ctx, `SELECT NULLIF("after"->>'flow_id','')::bigint
  FROM `+s.table("operation_log")+`
 WHERE entity_type='submission' AND entity_id=$1 AND action='APPROVE'
   AND "after"->>'contract'='supply.handling_approval'
 ORDER BY id DESC LIMIT 1`, submissionID).Scan(&flowID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, tx.Commit()
	}
	if err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE `+s.table("onboarding_node")+`
   SET status='COMPLETED', completed_at=now(), note=$2
 WHERE flow_id=$1 AND node_key='CONFIG' AND status='IN_PROGRESS'`, flowID, note); err != nil {
		return 0, err
	}
	var remainingNodes int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM `+s.table("onboarding_node")+`
 WHERE flow_id=$1 AND enabled AND status NOT IN ('COMPLETED','DONE','CANCELED')`, flowID).Scan(&remainingNodes); err != nil {
		return 0, err
	}
	if remainingNodes == 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE `+s.table("onboarding_flow")+`
   SET status='COMPLETED', current_node=NULL, updated_at=now() WHERE id=$1`, flowID); err != nil {
			return 0, err
		}
	}
	return 0, tx.Commit()
}

// GetByID 按主键取申报单（内部办理侧用：办理人手里只有申报号，没有 supplier_id）。
func (s *SubmissionStore) GetByID(ctx context.Context, id int64) (*SubmissionHeader, error) {
	var item SubmissionHeader
	var submitted sql.NullTime
	err := s.db.QueryRowContext(ctx, `SELECT id, COALESCE(submission_no,''), COALESCE(submitter_name,''), supplier_id, kind, region, status, COALESCE(reason,''), revision,
created_at, updated_at, submitted_at FROM `+s.table("submission")+` WHERE id=$1`, id).
		Scan(&item.ID, &item.SubmissionNo, &item.SubmitterName, &item.SupplierID, &item.Kind, &item.Region, &item.Status, &item.Reason,
			&item.Revision, &item.CreatedAt, &item.UpdatedAt, &submitted)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, supply.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if submitted.Valid {
		item.SubmittedAt = &submitted.Time
	}
	return &item, nil
}

// FlowAssigneeForSubmission 读该申报审批时建立的办理流程与办理人。
//
// 权威来源是审批那一刻写下的 operation_log.after.flow_id（不是 resource.flow_id：
// 那是「最近一批」的指针，多批并行时会指到别的批次），再用它取 CONFIG 节点的办理人。
func (s *SubmissionStore) FlowAssigneeForSubmission(ctx context.Context, submissionID int64) (flowID, nodeID, assigneeID int64, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT NULLIF("after"->>'flow_id','')::bigint
  FROM `+s.table("operation_log")+`
 WHERE entity_type='submission' AND entity_id=$1 AND action='APPROVE'
   AND "after"->>'contract'='supply.handling_approval'
 ORDER BY id DESC LIMIT 1`, submissionID).Scan(&flowID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, 0, supply.ErrNotFound
	}
	if err != nil {
		return 0, 0, 0, err
	}
	err = s.db.QueryRowContext(ctx, `SELECT id, COALESCE(assignee_id,0) FROM `+s.table("onboarding_node")+`
 WHERE flow_id=$1 AND node_key='CONFIG' AND enabled ORDER BY id DESC LIMIT 1`, flowID).Scan(&nodeID, &assigneeID)
	if errors.Is(err, sql.ErrNoRows) {
		return flowID, 0, 0, supply.ErrNotFound
	}
	return flowID, nodeID, assigneeID, err
}

// ApprovalExpectedRevisions 读审批信封里逐行钉住的资源版本（row_id → resource revision）。
//
// 上下架执行必须基于「审批时的资源版本」：审批后资源又被改过（改价、接入变更）时，
// 拿旧版本去执行会得到 BLOCKED，而不是把审批内容悄悄落到新事实上。
func (s *SubmissionStore) ApprovalExpectedRevisions(ctx context.Context, submissionID int64) (map[int64]uint64, error) {
	var raw []byte
	err := s.db.QueryRowContext(ctx, `SELECT "after" FROM `+s.table("operation_log")+`
 WHERE entity_type='submission' AND entity_id=$1 AND action='APPROVE'
   AND "after"->>'contract'='supply.handling_approval'
 ORDER BY id DESC LIMIT 1`, submissionID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return map[int64]uint64{}, supply.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var approval NativeApproval
	if err := json.Unmarshal(raw, &approval); err != nil {
		return nil, supply.ErrReadContract
	}
	out := make(map[int64]uint64, len(approval.Rows))
	for _, row := range approval.Rows {
		rowID, convErr := strconv.ParseInt(row.ID, 10, 64)
		if convErr != nil || rowID <= 0 {
			return nil, supply.ErrReadContract
		}
		out[rowID] = row.ExpectedRevision
	}
	return out, nil
}

// SupplierRegion 取供应商主体区域（申报单的 region 由主体决定）。
func (s *SubmissionStore) SupplierRegion(ctx context.Context, supplierID int64) (string, error) {
	var region string
	err := s.db.QueryRowContext(ctx, `SELECT region FROM `+s.table("supplier")+` WHERE id=$1`, supplierID).Scan(&region)
	if errors.Is(err, sql.ErrNoRows) {
		return "", supply.ErrNotFound
	}
	return region, err
}

// ModelOptions 分页搜索可选标准模型（仅 ACTIVE）。
func (s *SubmissionStore) ModelOptions(ctx context.Context, keyword string, page, size int) ([]SubmissionModelOption, int64, error) {
	args := []any{}
	clause := "status='ACTIVE'"
	if kw := strings.TrimSpace(keyword); kw != "" {
		args = append(args, "%"+kw+"%")
		clause += " AND (name ILIKE $1 OR official_id ILIKE $1 OR company ILIKE $1)"
	}
	var total int64
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM `+s.table("standard_model")+` WHERE `+clause, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	query := `SELECT id, name, COALESCE(official_id,''), COALESCE(company,'') FROM ` + s.table("standard_model") +
		` WHERE ` + clause + ` ORDER BY company, name LIMIT $` + itoa(len(args)+1) + ` OFFSET $` + itoa(len(args)+2)
	args = append(args, size, (page-1)*size)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rows.Close() }()
	list := make([]SubmissionModelOption, 0, size)
	for rows.Next() {
		var item SubmissionModelOption
		if err := rows.Scan(&item.ID, &item.Name, &item.OfficialID, &item.Company); err != nil {
			return nil, 0, err
		}
		list = append(list, item)
	}
	return list, total, rows.Err()
}

// syncRows 按行 id 做增量同步：带 id 的更新、不带的新增、未出现的删除。
//
// 为什么不能"删了重插"：test_job_id / resource_id 挂在行 id 上，
// 删掉重插会让已完成的测试结果全部丢失（前端流程是"先测再提交"，中途还会保存草稿）。
// 另外 test_api_key 传空表示"沿用原值"——接口从不回传密钥，前端拿不到旧值。
func syncRows(ctx context.Context, tx *sql.Tx, table, groupTable string, submissionID int64, rows []SubmissionRowInput) error {
	kept := make([]int64, 0, len(rows))
	for _, row := range rows {
		if row.ID > 0 {
			var existingKey string
			if err := tx.QueryRowContext(ctx, `SELECT COALESCE(test_api_key_enc,'') FROM `+table+`
WHERE id=$1 AND submission_id=$2`, row.ID, submissionID).Scan(&existingKey); err != nil {
				return err
			}
			effectiveKey := row.SealedAPIKey
			if strings.TrimSpace(effectiveKey) == "" {
				effectiveKey = existingKey // 前端不回传密钥：留空表示沿用
			}
			signature, err := groupProtocolSignature(ctx, tx, groupTable, row.TestConfigGroupID)
			if err != nil {
				return err
			}
			// URL/Key 以配置组当前值为准（前端不回传时同源），并回写行字段。
			groupBase, groupKey, err := groupTestTarget(ctx, tx, groupTable, row.TestConfigGroupID)
			if err != nil {
				return err
			}
			effectiveBase := strings.TrimSpace(row.TestBaseURL)
			if effectiveBase == "" {
				effectiveBase = groupBase
			}
			if strings.TrimSpace(effectiveKey) == "" {
				effectiveKey = groupKey
			}
			fingerprint := tpdomain.TargetFingerprint(row.StandardModelID, row.SupplierModelName, effectiveBase, effectiveKey, signature)
			result, err := tx.ExecContext(ctx, `UPDATE `+table+`
SET standard_model_id=$3, supplier_model_name=$4, coefficient=$5::numeric,
    test_base_url=NULLIF($6,''), test_api_key_enc=COALESCE(NULLIF($7,''), test_api_key_enc),
    test_fingerprint=NULLIF($8,''), participate_test=$9, test_config_group_id=$10
WHERE id=$1 AND submission_id=$2`,
				row.ID, submissionID, row.StandardModelID, row.SupplierModelName,
				row.Coefficient, effectiveBase, effectiveKey, fingerprint, row.ParticipateTest,
				nullableTestConfigGroupID(row.TestConfigGroupID))
			if err != nil {
				return err
			}
			if affected, err := result.RowsAffected(); err != nil {
				return err
			} else if affected == 0 {
				return supply.ErrRevisionConflict
			}
			kept = append(kept, row.ID)
			continue
		}
		var newID int64
		// 新增行同样按组取值：前端不回传 URL/Key 时，行字段为空会算出与读侧不同的指纹。
		newBase, newKey, err := groupTestTarget(ctx, tx, groupTable, row.TestConfigGroupID)
		if err != nil {
			return err
		}
		if v := strings.TrimSpace(row.TestBaseURL); v != "" {
			newBase = v
		}
		if v := strings.TrimSpace(row.SealedAPIKey); v != "" {
			newKey = v
		}
		if err := tx.QueryRowContext(ctx, `INSERT INTO `+table+`
(submission_id, standard_model_id, supplier_model_name, coefficient, test_base_url, test_api_key_enc, participate_test, row_status, test_fingerprint, test_config_group_id)
VALUES ($1,$2,$3,$4::numeric,NULLIF($5,''),NULLIF($6,''),$8,'PENDING',$7,$9) RETURNING id`,
			submissionID, row.StandardModelID, row.SupplierModelName, row.Coefficient, newBase, newKey,
			tpdomain.TargetFingerprint(row.StandardModelID, row.SupplierModelName, newBase, newKey,
				groupProtocolSignatureOrEmpty(ctx, tx, groupTable, row.TestConfigGroupID)),
			row.ParticipateTest, nullableTestConfigGroupID(row.TestConfigGroupID)).Scan(&newID); err != nil {
			return err
		}
		kept = append(kept, newID)
	}
	if len(kept) == 0 {
		_, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE submission_id=$1`, submissionID)
		return err
	}
	placeholders := make([]string, 0, len(kept)+1)
	args := []any{submissionID}
	for i, rowID := range kept {
		args = append(args, rowID)
		placeholders = append(placeholders, "$"+itoa(i+2))
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE submission_id=$1 AND id NOT IN (`+strings.Join(placeholders, ",")+`)`, args...)
	return err
}

func insertRows(ctx context.Context, tx *sql.Tx, table, groupTable string, submissionID int64, rows []SubmissionRowInput) error {
	for _, row := range rows {
		if _, err := tx.ExecContext(ctx, `INSERT INTO `+table+`
(submission_id, standard_model_id, supplier_model_name, coefficient, test_base_url, test_api_key_enc, participate_test, row_status, test_config_group_id, resource_id)
VALUES ($1,$2,$3,$4::numeric,NULLIF($5,''),NULLIF($6,''),$7,'PENDING',$8,NULLIF($9::bigint,0))`,
			submissionID, row.StandardModelID, row.SupplierModelName, row.Coefficient, row.TestBaseURL, row.SealedAPIKey,
			row.ParticipateTest, nullableTestConfigGroupID(row.TestConfigGroupID), row.ResourceID); err != nil {
			return err
		}
	}
	return nil
}

// SubmissionResourceFact 是「已接入资源」的申报校验事实（改价 / 下架 / 上架共用）。
//
// 只取判定需要的列：归属、模型、节点、当前系数与状态、是否准入过。
// 资源版本不在这一列里（resource 表没有 revision 列，版本在规范信封里），
// 上下架执行时用的是「审批信封钉住的版本」，见 ApprovalExpectedRevisions。
// 供应商门户不挂 RequirePerm，所以归属校验必须在这一层做，不能靠请求参数。
type SubmissionResourceFact struct {
	ID              int64
	SupplierID      int64
	StandardModelID int64
	SupplierModelID string
	Region          string
	Coefficient     string
	State           string
	EverAdmitted    bool
	// OpenLinks / ArchivedLinks 是该资源名下客户绑定的状态分布（原型「未归档」的等价物）：
	// 全部已归档 = 这个来源在客户侧已经退役，不该再在它上面发起改价/上下架。
	OpenLinks     int
	ArchivedLinks int
}

// ResourceFact 读一条资源的申报校验事实；不属于该供应商时返回 supply.ErrNotFound。
func (s *SubmissionStore) ResourceFact(ctx context.Context, supplierID, resourceID int64) (*SubmissionResourceFact, error) {
	var fact SubmissionResourceFact
	err := s.db.QueryRowContext(ctx, `SELECT r.id, r.supplier_id, r.standard_model_id, COALESCE(r.supplier_model_name,''), r.region,
       COALESCE(r.coefficient::text,''), r.state, r.ever_admitted,
       count(l.id) FILTER (WHERE l.archived = FALSE),
       count(l.id) FILTER (WHERE l.archived = TRUE)
  FROM `+s.table("resource")+` r
  LEFT JOIN `+s.table("customer_resource_link")+` l ON l.resource_id = r.id
 WHERE r.id=$1 AND r.supplier_id=$2
 GROUP BY r.id`, resourceID, supplierID).
		Scan(&fact.ID, &fact.SupplierID, &fact.StandardModelID, &fact.SupplierModelID, &fact.Region,
			&fact.Coefficient, &fact.State, &fact.EverAdmitted, &fact.OpenLinks, &fact.ArchivedLinks)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, supply.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &fact, nil
}

// OpenAppliedResourceIDs 返回这些资源里「已有未结申请」的那部分。
//
// kinds 由调用方给：改价只跟改价互斥（可以同时挂一条下架申请），
// 上下架则把两种上下架一起算，避免同一资源既申请下架又申请上架。
func (s *SubmissionStore) OpenAppliedResourceIDs(ctx context.Context, supplierID int64, kinds []string, resourceIDs []int64) (map[int64]struct{}, error) {
	out := map[int64]struct{}{}
	if len(kinds) == 0 || len(resourceIDs) == 0 {
		return out, nil
	}
	kindPlaceholders := make([]string, 0, len(kinds))
	args := []any{supplierID}
	for i, kind := range kinds {
		args = append(args, kind)
		kindPlaceholders = append(kindPlaceholders, "$"+itoa(i+2))
	}
	args = append(args, resourceIDs)
	query := `SELECT DISTINCT r.resource_id
  FROM ` + s.table("submission") + ` s
  JOIN ` + s.table("submission_row") + ` r ON r.submission_id = s.id
 WHERE s.supplier_id = $1 AND s.kind IN (` + strings.Join(kindPlaceholders, ",") + `)
   AND s.status IN ('PENDING_APPROVAL','PROCESSING')
   AND r.resource_id = ANY($` + itoa(len(args)) + `::bigint[])`
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = struct{}{}
	}
	return out, rows.Err()
}

// groupProtocolSignature 取配置组的协议签名，供指纹使用。
//
// groupID 为空或组已不存在时返回 "default"（= 没选协议，走平台默认），
// 而不是空串——空串会让「组查不到」和「签名算出来是空」在哈希里撞在一起。
// groupTestTarget 取配置组当前的测试地址与凭据。
//
// 与读侧（applyTestStaleness）同一取数口径：读侧一直用组当前值算指纹，
// 而保存申报时用的是前端传来的行字段。任务 23 起前端不再传 URL/Key（服务端按组回填），
// 行字段为空，于是「发单指纹」按空 URL 算、「当前指纹」按组 URL 算，两者永不相等，
// 结果就是测试跑成功也一直显示「已失效」（2026-12-03 反馈）。
// 现在保存一侧也先取组值兜底，并回写行字段，保证两边同源。
func groupTestTarget(ctx context.Context, tx *sql.Tx, groupTable string, groupID int64) (baseURL, apiKey string, err error) {
	if groupID <= 0 {
		return "", "", nil
	}
	var base, key sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT COALESCE(base_url,''), COALESCE(api_key_enc,'') FROM `+groupTable+` WHERE id = $1`, groupID).Scan(&base, &key)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", nil
	}
	if err != nil {
		return "", "", err
	}
	return strings.TrimSpace(base.String), strings.TrimSpace(key.String), nil
}

func groupProtocolSignature(ctx context.Context, tx *sql.Tx, groupTable string, groupID int64) (string, error) {
	if groupID <= 0 {
		return tpdomain.ProtocolSignatureEmpty, nil
	}
	var raw []byte
	err := tx.QueryRowContext(ctx, `SELECT protocols FROM `+groupTable+` WHERE id = $1`, groupID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return tpdomain.ProtocolSignatureEmpty, nil
	}
	if err != nil {
		return "", err
	}
	items, _ := decodeTestConfigProtocols(raw)
	return tpdomain.ProtocolSignature(items), nil
}

// groupProtocolSignatureOrEmpty 是 groupProtocolSignature 的「吞错」版本，
// 只给既有的 insertRows 用（那里本来就不返回错误给行级指纹，保持签名不变）。
func groupProtocolSignatureOrEmpty(ctx context.Context, tx *sql.Tx, groupTable string, groupID int64) string {
	signature, err := groupProtocolSignature(ctx, tx, groupTable, groupID)
	if err != nil {
		return tpdomain.ProtocolSignatureEmpty
	}
	return signature
}

func nullableString(value sql.NullString) *string {
	if !value.Valid {
		return nil
	}
	trimmed := value.String
	return &trimmed
}

// itoa 避免为一个占位符引入 strconv 依赖链噪声。
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	digits := make([]byte, 0, 4)
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	return string(digits)
}

// TestRow 是发起测试所需的一行信息（含供应商主体名，平台要求 owner）。
type TestRow struct {
	RowID             int64
	SubmissionID      int64
	StandardModelID   int64
	OfficialID        string
	SupplierModelName string
	// ParticipateTest 表示该行勾选了压力测试。
	ParticipateTest bool
	TestBaseURL     string
	SealedAPIKey    string
	// EffectiveBaseURL / EffectiveAPIKey 是**该行所挂配置组的当前凭据**（000052）。
	// 发测试只用它们；上面两列只是行上的历史快照。
	EffectiveBaseURL string
	EffectiveAPIKey  string
	// TestConfigGroupID / Name / Enabled 是行挂的组（000052）。
	// 组已停用时 Enabled=false，但**仍允许发测试**（在途申报不能被卡死）。
	TestConfigGroupID      int64
	TestConfigGroupName    string
	TestConfigGroupEnabled bool
	// EffectiveProtocols 是该行所挂配置组选中的接口协议（000087）。
	// 发单时按它拼 params.probes；空 = 不传 probes，沿用平台默认。
	EffectiveProtocols []tpdomain.Protocol
	Coefficient        string
	Region             string
	SupplierID         int64
	SupplierName       string
	TestFingerprint    string
	ResourceID         *int64
	TestJobID          *int64
	StressJobID        *int64
	// 下面几组用于判断「能否跳过重测」：状态 + 发单时指纹 + 有没有报告。
	TestJobStatus        string
	TestJobFingerprint   string
	TestJobVerdict       string
	TestJobHasReport     bool
	StressJobStatus      string
	StressJobFingerprint string
	StressJobVerdict     string
	StressJobHasReport   bool
	SubmissionStatus     string
}

// TestRow 取某一行（限定供应商，防越权）。
func (s *SubmissionStore) TestRow(ctx context.Context, supplierID, submissionID, rowID int64) (*TestRow, error) {
	var item TestRow
	var resourceID, jobID, stressJobID sql.NullInt64
	var protocols []byte
	err := s.db.QueryRowContext(ctx, `
SELECT r.id, r.submission_id, r.standard_model_id, COALESCE(m.official_id,''), r.supplier_model_name, r.participate_test, COALESCE(r.test_base_url,''),
       COALESCE(r.test_api_key_enc,''), r.coefficient::text, sub.region, sub.supplier_id, sp.name,
       COALESCE(r.test_fingerprint,''), r.resource_id, r.test_job_id, r.stress_job_id, sub.status,
       COALESCE(cj.status,''), COALESCE(cj.target_fingerprint,''),
       COALESCE((SELECT tr.verdict FROM `+s.table("test_report")+` tr WHERE tr.test_job_id = cj.id ORDER BY tr.id DESC LIMIT 1),''),
		COALESCE(sj.status,''), COALESCE(sj.target_fingerprint,''),
		COALESCE((SELECT tr.verdict FROM `+s.table("test_report")+` tr WHERE tr.test_job_id = sj.id ORDER BY tr.id DESC LIMIT 1),''),
		COALESCE(g.base_url,''), COALESCE(g.api_key_enc,''),
		COALESCE(g.id,0), COALESCE(g.name,''), COALESCE(g.enabled,false), COALESCE(g.protocols,'[]'::jsonb),
		EXISTS(SELECT 1 FROM `+s.table("test_report")+` tr WHERE tr.test_job_id = cj.id),
		EXISTS(SELECT 1 FROM `+s.table("test_report")+` tr WHERE tr.test_job_id = sj.id)
FROM `+s.table("submission_row")+` r
JOIN `+s.table("standard_model")+` m ON m.id = r.standard_model_id
JOIN `+s.table("submission")+` sub ON sub.id = r.submission_id
JOIN `+s.table("supplier")+` sp ON sp.id = sub.supplier_id
LEFT JOIN `+s.table("supplier_test_config_group")+` g ON g.id = r.test_config_group_id
LEFT JOIN `+s.table("test_job")+` cj ON cj.id = r.test_job_id
LEFT JOIN `+s.table("test_job")+` sj ON sj.id = r.stress_job_id
WHERE r.id=$1 AND r.submission_id=$2 AND sub.supplier_id=$3`, rowID, submissionID, supplierID).
		Scan(&item.RowID, &item.SubmissionID, &item.StandardModelID, &item.OfficialID, &item.SupplierModelName, &item.ParticipateTest, &item.TestBaseURL,
			&item.SealedAPIKey, &item.Coefficient, &item.Region, &item.SupplierID, &item.SupplierName,
			&item.TestFingerprint, &resourceID, &jobID, &stressJobID, &item.SubmissionStatus,
			&item.TestJobStatus, &item.TestJobFingerprint, &item.TestJobVerdict,
			&item.StressJobStatus, &item.StressJobFingerprint, &item.StressJobVerdict,
			&item.EffectiveBaseURL, &item.EffectiveAPIKey,
			&item.TestConfigGroupID, &item.TestConfigGroupName, &item.TestConfigGroupEnabled, &protocols,
			&item.TestJobHasReport, &item.StressJobHasReport)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, supply.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if resourceID.Valid {
		item.ResourceID = &resourceID.Int64
	}
	if jobID.Valid {
		item.TestJobID = &jobID.Int64
	}
	if stressJobID.Valid {
		item.StressJobID = &stressJobID.Int64
	}
	if item.EffectiveProtocols, err = decodeTestConfigProtocols(protocols); err != nil {
		return nil, err
	}
	return &item, nil
}

// RowTestSnapshot 是「查测试进度」用的**只读**视图。
//
// 为什么要单独一条读路径：原来查进度和发起测试共用 startRowTest，
// 一个 GET 也会去调测试平台发单。结果是供应商在页面上点「刷新结果」，
// 平台那边却真的又起了一轮压测（2026-10-28 实测复现）。
type RowTestSnapshot struct {
	JobID   *int64
	Status  string
	Verdict string
	Stale   bool
	HasJob  bool
	// StartedAt 是任务建单时间，页面用它算「已用 N 秒」（刷新后也不会从 0 开始）。
	StartedAt *time.Time
	// 下面三个是报告里的展示指标（连通看延迟，压测看 RPS/TPS）。
	ConnectionMS string
	RPS          string
	TPS          string
}

// newRowTestSnapshot 把一组可空列整理成快照（两个查询共用，避免失效判定写两遍）。
func newRowTestSnapshot(rowFingerprint string, jobID sql.NullInt64, status, jobFP, verdict sql.NullString, createdAt sql.NullTime) RowTestSnapshot {
	snap := RowTestSnapshot{Status: status.String, Verdict: verdict.String}
	if jobID.Valid {
		id := jobID.Int64
		snap.JobID = &id
		snap.HasJob = true
	}
	if createdAt.Valid {
		started := createdAt.Time
		snap.StartedAt = &started
	}
	// 老数据可能没有指纹：只有两者都存在且不等才算失效（与 Rows 的口径一致）。
	snap.Stale = rowFingerprint != "" && jobFP.Valid && jobFP.String != "" && rowFingerprint != jobFP.String
	return snap
}

// RowTestProgress 是一行的两类测试进度（列表轮询用）。
type RowTestProgress struct {
	RowID        int64
	Connectivity RowTestSnapshot
	Stress       RowTestSnapshot
}

// TestProgress 批量读一张申报单里所有行的测试进度，纯读、一次查询。
//
// 页面在等结果时要每隔几秒看一眼，逐行调 TestSnapshot 会变成 N 个请求；
// 这里一次把两类都带回来，前端按 row_id 合并即可。
func (s *SubmissionStore) TestProgress(ctx context.Context, supplierID, submissionID int64) ([]RowTestProgress, error) {
	result, err := s.db.QueryContext(ctx, `
SELECT r.id, COALESCE(r.test_fingerprint,''),
       cj.id, cj.status, cj.target_fingerprint, crep.verdict, crep.connection_ms::text, cj.created_at,
       sj.id, sj.status, sj.target_fingerprint, srep.verdict, srep.rps::text, srep.tps::text, sj.created_at
FROM `+s.table("submission_row")+` r
JOIN `+s.table("submission")+` sub ON sub.id = r.submission_id
LEFT JOIN `+s.table("test_job")+` cj ON cj.id = r.test_job_id
LEFT JOIN LATERAL (
  SELECT verdict, connection_ms FROM `+s.table("test_report")+`
  WHERE test_job_id = cj.id ORDER BY id DESC LIMIT 1
) crep ON TRUE
LEFT JOIN `+s.table("test_job")+` sj ON sj.id = r.stress_job_id
LEFT JOIN LATERAL (
  SELECT verdict, rps, tps FROM `+s.table("test_report")+`
  WHERE test_job_id = sj.id ORDER BY id DESC LIMIT 1
) srep ON TRUE
WHERE r.submission_id=$1 AND sub.supplier_id=$2
ORDER BY r.id`, submissionID, supplierID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = result.Close() }()
	list := make([]RowTestProgress, 0, 8)
	for result.Next() {
		var item RowTestProgress
		var rowFP string
		var connID, stressID sql.NullInt64
		var connStatus, connFP, connVerdict, connMS sql.NullString
		var stressStatus, stressFP, stressVerdict, rps, tps sql.NullString
		var connAt, stressAt sql.NullTime
		if err := result.Scan(&item.RowID, &rowFP,
			&connID, &connStatus, &connFP, &connVerdict, &connMS, &connAt,
			&stressID, &stressStatus, &stressFP, &stressVerdict, &rps, &tps, &stressAt); err != nil {
			return nil, err
		}
		item.Connectivity = newRowTestSnapshot(rowFP, connID, connStatus, connFP, connVerdict, connAt)
		item.Connectivity.ConnectionMS = connMS.String
		item.Stress = newRowTestSnapshot(rowFP, stressID, stressStatus, stressFP, stressVerdict, stressAt)
		item.Stress.RPS, item.Stress.TPS = rps.String, tps.String
		list = append(list, item)
	}
	return list, result.Err()
}

// TestSnapshot 读某一行的测试结果快照，不触发任何写操作。
func (s *SubmissionStore) TestSnapshot(ctx context.Context, supplierID, submissionID, rowID int64, platformCategory string) (*RowTestSnapshot, error) {
	var rowFingerprint string
	var connJobID, stressJobID sql.NullInt64
	var connStatus, connFP, connVerdict, connMS sql.NullString
	var stressStatus, stressFP, stressVerdict, rps, tps sql.NullString
	var connAt, stressAt sql.NullTime
	err := s.db.QueryRowContext(ctx, `
SELECT COALESCE(r.test_fingerprint,''),
       cj.id, cj.status, cj.target_fingerprint, crep.verdict, crep.connection_ms::text, cj.created_at,
       sj.id, sj.status, sj.target_fingerprint, srep.verdict, srep.rps::text, srep.tps::text, sj.created_at
FROM `+s.table("submission_row")+` r
JOIN `+s.table("submission")+` sub ON sub.id = r.submission_id
LEFT JOIN `+s.table("test_job")+` cj ON cj.id = r.test_job_id
LEFT JOIN LATERAL (
  SELECT verdict, connection_ms FROM `+s.table("test_report")+`
  WHERE test_job_id = cj.id ORDER BY id DESC LIMIT 1
) crep ON TRUE
LEFT JOIN `+s.table("test_job")+` sj ON sj.id = r.stress_job_id
LEFT JOIN LATERAL (
  SELECT verdict, rps, tps FROM `+s.table("test_report")+`
  WHERE test_job_id = sj.id ORDER BY id DESC LIMIT 1
) srep ON TRUE
WHERE r.id=$1 AND r.submission_id=$2 AND sub.supplier_id=$3`, rowID, submissionID, supplierID).
		Scan(&rowFingerprint,
			&connJobID, &connStatus, &connFP, &connVerdict, &connMS, &connAt,
			&stressJobID, &stressStatus, &stressFP, &stressVerdict, &rps, &tps, &stressAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, supply.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if platformCategory == "stress" {
		snap := newRowTestSnapshot(rowFingerprint, stressJobID, stressStatus, stressFP, stressVerdict, stressAt)
		snap.RPS, snap.TPS = rps.String, tps.String
		return &snap, nil
	}
	snap := newRowTestSnapshot(rowFingerprint, connJobID, connStatus, connFP, connVerdict, connAt)
	snap.ConnectionMS = connMS.String
	return &snap, nil
}

// TestCredential 读本主体的准入测试凭据（000046）；未登记返回 (nil, nil)。
//
// 与 SupplierCredentialStore.Get 是同一份 SQL——这里只是给申报侧的调用方
// 一个不必额外持有凭据仓储的入口。
// nullableTestConfigGroupID 把 0 当成 SQL NULL（未挂组）。
func nullableTestConfigGroupID(groupID int64) any {
	if groupID <= 0 {
		return nil
	}
	return groupID
}

// deprecatedTestCredentialRemoved 说明 TestCredential 的去向，仅供检索。
//
// 000052 起「主体级一条凭据」被「多配置组」取代，行级凭据统一按
// submission_row.test_config_group_id 取（TestConfigGroupStore.GetForTest /
// ListCredentials）。不要再从这里按 supplier_id 取凭据，否则多组会被压回一组。
func (s *SubmissionStore) TestCredentialLegacy(ctx context.Context, supplierID int64) (*SupplierTestCredential, error) {
	return (&SupplierCredentialStore{db: s.db, schema: s.schema}).Get(ctx, supplierID)
}

// RefreshRowSnapshot 把主体凭据与指纹写到某一行的快照列上。
//
// 发单前调用：让「行指纹」与「即将发出去的任务指纹」从同一份凭据算出来，
// 之后供应商改凭据 → 两者不等 → 结果被判失效，准入侧也拿不到旧报告的背书。
func (s *SubmissionStore) RefreshRowSnapshot(ctx context.Context, rowID int64, baseURL, apiKey, fingerprint, category string) error {
	if rowID <= 0 {
		return supply.ErrNotFound
	}
	// 指纹按门类分开存：连通与压测共用一列时，压测会把连通性的指纹覆盖掉，
	// 供应商侧就莫名其妙变成"需重测 · 测试目标已变更"（000075）。
	column := "test_fingerprint"
	if category == "stress" {
		column = "stress_fingerprint"
	} else {
		column = "connectivity_fingerprint"
	}
	_, err := s.db.ExecContext(ctx, `UPDATE `+s.table("submission_row")+`
SET test_base_url = NULLIF($2,''), test_api_key_enc = NULLIF($3,''), `+column+` = NULLIF($4,''), test_fingerprint = NULLIF($4,'')
WHERE id = $1`, rowID, strings.TrimSpace(baseURL), apiKey, fingerprint)
	return err
}

// EnsureTestResource 保证该行有一个可挂靠的资源（Q13：测试前先建 PENDING_TEST 资源）。
// 已有 resource_id 直接复用；否则建一条并回写。
func (s *SubmissionStore) EnsureTestResource(ctx context.Context, row *TestRow) (int64, error) {
	if row == nil {
		return 0, supply.ErrNotFound
	}
	if row.ResourceID != nil {
		return *row.ResourceID, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	var modelName string
	if err := tx.QueryRowContext(ctx, `SELECT name FROM `+s.table("standard_model")+` WHERE id=$1`, row.StandardModelID).Scan(&modelName); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, supply.ErrNotFound
		}
		return 0, err
	}
	// 一个申报行最多对应一个资源（产品《供应商申报相关规则解释》§2）。
	//
	// 原先按 (supplier_id, standard_model_id, region) 唯一 + ON CONFLICT 复用：
	// 那是「同一主体同一模型只有一个资源」的旧口径，与 §2「即使接入平台、接口模型 ID、
	// Base URL、API Key、资源类型及采购价格完全相同，也允许合法新增」冲突，
	// 唯一索引已由 000088 降级为普通索引，这里改为**按申报行**判重。
	var existingResource int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(resource_id,0) FROM `+s.table("submission_row")+` WHERE id=$1`, row.RowID).Scan(&existingResource); err != nil {
		return 0, err
	}
	if existingResource > 0 {
		return existingResource, nil
	}
	if err := tx.QueryRowContext(ctx, `INSERT INTO `+s.table("resource")+`
(standard_model_id, supplier_id, supplier_model_name, standard_model_name_snapshot, region, coefficient, state, buyer_id)
VALUES ($1,$2,$3,$4,$5,$6::numeric,'PENDING_TEST',
        (SELECT new_staff_id FROM `+s.table("assignment_log")+`
          WHERE entity_type='supplier' AND entity_id=$2 AND field='buyer_id'
          ORDER BY id DESC LIMIT 1))
RETURNING id`,
		row.StandardModelID, row.SupplierID, row.SupplierModelName, modelName, row.Region, row.Coefficient).Scan(&existingResource); err != nil {
		return 0, err
	}
	resourceID := existingResource
	if _, err := tx.ExecContext(ctx, `UPDATE `+s.table("submission_row")+` SET resource_id=$2 WHERE id=$1`, row.RowID, resourceID); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return resourceID, nil
}

// AttachTestJob 把测试任务回写到申报行（打通的关键一步）。
// category 为 baseline 写 test_job_id，stress 写 stress_job_id——两个槽位互不覆盖。
func (s *SubmissionStore) AttachTestJob(ctx context.Context, rowID, jobID int64, category string) error {
	column := "test_job_id"
	// 只有压力测试才把 participate_test 置 true：它表示「压力测试勾选」，
	// 由连通测试顺手打开会让勾选语义失效（旧实现即如此）。
	if category == "stress" {
		column = "stress_job_id"
	}
	flag := column == "stress_job_id"
	_, err := s.db.ExecContext(ctx, `UPDATE `+s.table("submission_row")+`
SET `+column+`=$2, participate_test=CASE WHEN $3 THEN true ELSE participate_test END WHERE id=$1`, rowID, jobID, flag)
	return err
}

func itoa64(n int64) string {
	if n == 0 {
		return "0"
	}
	negative := n < 0
	if negative {
		n = -n
	}
	digits := make([]byte, 0, 20)
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	if negative {
		return "-" + string(digits)
	}
	return string(digits)
}

// SubmitterName 解析提交人显示名：优先联系人，退到供应商名称。
// 账户体系与主体未打通（本地 supplier.contact 为空），这里只做尽力而为的回退。
func (s *SubmissionStore) SubmitterName(ctx context.Context, supplierID int64) (string, error) {
	var name string
	err := s.db.QueryRowContext(ctx, `
SELECT COALESCE(NULLIF(sp.contact,''), NULLIF(sp.name,''), '')
FROM `+s.table("supplier")+` sp WHERE sp.id = $1`, supplierID).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return name, err
}

// ActiveModelCatalog 取启用中的标准模型，供导入模板与匹配使用。
func (s *SubmissionStore) ActiveModelCatalog(ctx context.Context) ([]supply.ImportModel, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT id, name, COALESCE(official_id,''), COALESCE(company,''), COALESCE(model_type,'')
FROM `+s.table("standard_model")+`
WHERE status = 'ACTIVE'
ORDER BY company, name`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	list := make([]supply.ImportModel, 0, 64)
	for rows.Next() {
		var item supply.ImportModel
		if err := rows.Scan(&item.ID, &item.Name, &item.OfficialID, &item.Company, &item.ModelType); err != nil {
			return nil, err
		}
		list = append(list, item)
	}
	return list, rows.Err()
}

// SubmissionFilterOption 是列表筛选项（按该供应商已有数据收窄，避免给空选项）。
type SubmissionFilterOption struct {
	Companies  []string
	ModelTypes []string
	Regions    []string
	Submitters []string
}

// FilterOptions 汇总当前供应商可用的筛选值。
func (s *SubmissionStore) FilterOptions(ctx context.Context, supplierID int64) (*SubmissionFilterOption, error) {
	option := &SubmissionFilterOption{}
	collect := func(query string, args []any, target *[]string) error {
		rows, err := s.db.QueryContext(ctx, query, args...)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var value string
			if err := rows.Scan(&value); err != nil {
				return err
			}
			if strings.TrimSpace(value) != "" {
				*target = append(*target, value)
			}
		}
		return rows.Err()
	}
	base := `SELECT DISTINCT %s FROM ` + s.table("submission") + ` sub
JOIN ` + s.table("submission_row") + ` r ON r.submission_id = sub.id
JOIN ` + s.table("standard_model") + ` m ON m.id = r.standard_model_id
WHERE sub.supplier_id = $1 AND %s <> '' ORDER BY 1`
	if err := collect(fmt.Sprintf(base, "m.company", "m.company"), []any{supplierID}, &option.Companies); err != nil {
		return nil, err
	}
	if err := collect(fmt.Sprintf(base, "m.model_type", "m.model_type"), []any{supplierID}, &option.ModelTypes); err != nil {
		return nil, err
	}
	if err := collect(`SELECT DISTINCT region FROM `+s.table("submission")+`
WHERE supplier_id = $1 AND COALESCE(region,'') <> '' ORDER BY 1`, []any{supplierID}, &option.Regions); err != nil {
		return nil, err
	}
	if err := collect(`SELECT DISTINCT submitter_name FROM `+s.table("submission")+`
WHERE supplier_id = $1 AND COALESCE(submitter_name,'') <> '' ORDER BY 1`, []any{supplierID}, &option.Submitters); err != nil {
		return nil, err
	}
	return option, nil
}

// SetRowConnectivity 写入某次申报各行的连通性探测结果。
//
// 迁移 000071 新增两列：connectivity_status（PASS/FAIL/NULL=未探测）与
// connectivity_note（失败原因）。历史数据为 NULL，审批侧按「视为通过」处理，
// 避免旧单被卡住。
func (s *SubmissionStore) SetRowConnectivity(ctx context.Context, results map[int64]RowConnectivity) error {
	if len(results) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for id, r := range results {
		if _, err := tx.ExecContext(ctx, `UPDATE `+s.table("submission_row")+`
SET connectivity_status=$2, connectivity_note=NULLIF($3,'') WHERE id=$1`, id, r.Status, r.Note); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// RowConnectivity 是一行的探测结论。
type RowConnectivity struct {
	Status string // PASS / FAIL
	Note   string // 失败原因，PASS 时为空
}

// RowProbeState 是一行的「探测结果 + 审批决定」，供供应商查看申报展示。
type RowProbeState struct {
	ProbeStatus   string
	ProbeNote     string
	Decision      string
	DecidedAt     *time.Time
	DecidedByName string
}

// RowProbeAndDecisions 批量取探测结果与审批决定。
//
// 容错：000071 迁移未执行时 connectivity_* 列不存在，这里返回空 map 且不报错——
// "查看申报"不能因为一个可选列没迁移就打不开。
func (s *SubmissionStore) RowProbeAndDecisions(ctx context.Context, submissionIDs []int64) map[int64]RowProbeState {
	out := map[int64]RowProbeState{}
	if len(submissionIDs) == 0 {
		return out
	}
	placeholders := make([]string, 0, len(submissionIDs))
	args := make([]any, 0, len(submissionIDs))
	for i, id := range submissionIDs {
		args = append(args, id)
		placeholders = append(placeholders, "$"+itoa(i+1))
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT r.id::text, COALESCE(r.connectivity_status,''), COALESCE(r.connectivity_note,''),
       r.decision, r.decided_at, COALESCE(st.name,'')
FROM `+s.table("submission_row")+` r
LEFT JOIN `+s.table("internal_staff")+` st ON st.id = r.decided_by
WHERE r.submission_id IN (`+strings.Join(placeholders, ",")+`)`, args...)
	if err != nil {
		return out
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var rawID, status, note, decision, name string
		var decidedAt sql.NullTime
		if err := rows.Scan(&rawID, &status, &note, &decision, &decidedAt, &name); err != nil {
			return map[int64]RowProbeState{}
		}
		id, convErr := strconv.ParseInt(rawID, 10, 64)
		if convErr != nil {
			continue
		}
		item := RowProbeState{ProbeStatus: status, ProbeNote: note, Decision: decision, DecidedByName: name}
		if decidedAt.Valid {
			t := decidedAt.Time.UTC()
			item.DecidedAt = &t
		}
		out[id] = item
	}
	return out
}

// MarkRowTestFailed 记录"发起测试失败"这一事实，供供应商页面显示原因。
// 之前调用方把错误吞掉，界面上只会看到"未测试"，排查只能靠翻日志。
func (s *SubmissionStore) MarkRowTestFailed(ctx context.Context, rowID int64, note string) error {
	if rowID <= 0 {
		return supply.ErrNotFound
	}
	_, err := s.db.ExecContext(ctx, `UPDATE `+s.table("submission_row")+`
SET connectivity_status = 'FAIL', connectivity_note = NULLIF($2,'')
WHERE id = $1 AND COALESCE(connectivity_status,'') <> 'PASS'`, rowID, strings.TrimSpace(note))
	return err
}

// RowsNotPassedConnectivity 返回本次申报中连通性尚未通过的模型名。
//
// ⚠️ 它只看 connectivity_status 列，**不知道测试目标是否已变更**（改协议/URL/Key/换组）。
// 因此**不要再用它做提交门禁**：任务 23 V4 实测过，改协议后页面已显示「已失效」，
// 这一列仍是 PASS，提交照样放行。提交门禁现在走 api 层的 unpassedConnectivityRows
// （同一套指纹口径，页面判失效与门禁判能不能提交是同一个结论）。
// 提交门禁用它：只有全部 PASS 才允许申报（2026-11-25 业务裁决）。
func (s *SubmissionStore) RowsNotPassedConnectivity(ctx context.Context, submissionID int64) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT supplier_model_name FROM `+s.table("submission_row")+`
WHERE submission_id = $1 AND COALESCE(row_status,'') <> 'CANCELED'
  AND COALESCE(connectivity_status,'') <> 'PASS'
ORDER BY id`, submissionID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		out = append(out, name)
	}
	return out, rows.Err()
}
