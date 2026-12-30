package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"

	"model_bss/internal/api/middleware"
	"model_bss/internal/domain/supply"
	tpdomain "model_bss/internal/domain/testplatform"
	"model_bss/internal/infra/supplypg"
	tpinfra "model_bss/internal/infra/testplatform"
	"model_bss/pkg/apperr"
	"model_bss/pkg/response"
)

// 申报单状态（Q-B 最小集）。前端按这些值推导 permissions 与列表筛选。
const (
	submissionDraft = "DRAFT"
	// submissionPendingTest 表示已提交但仍有模型未通过连通测试（原型「等待测试补齐」）。
	submissionPendingTest = "PENDING_TEST"
	submissionPending     = "PENDING_APPROVAL"
	submissionApproved    = "APPROVED"
	submissionRejected    = "REJECTED"
	submissionWithdrawn   = "WITHDRAWN"
)

// 申报类型（与前端 kind 一致）。
const (
	// submissionKindModelNew 是模型新增申报：要跑连通/压力测试，受提交门禁约束。
	submissionKindModelNew = "MODEL_NEW"
	// submissionKindPriceChange 是价格变更申报：只调采购系数，不换受测目标，不跑门禁。
	submissionKindPriceChange = "PRICE_CHANGE"
	// submissionKindOffline / submissionKindOnline 是资源上下架申报（v0.2.3 恢复供应商侧发起）：
	// 一个申请可以选多条已接入资源，审批通过后由指定办理人登记执行（生成并执行 plan）。
	// 与模型新增/改价共用同一套申报 + 审批，差异只在「审批通过后落到什么」。
	submissionKindOffline = "OFFLINE"
	submissionKindOnline  = "ONLINE"
)

// appliedSubmissionKinds 是「针对已接入资源」的申报类型：行里必须给 resource_id。
func appliedSubmissionKinds(kind string) bool {
	switch kind {
	case submissionKindPriceChange, submissionKindOffline, submissionKindOnline:
		return true
	}
	return false
}

// SupplierSubmissionService 组合申报的读写与测试发起。
//
// 凭据策略（路线 A，2026-10-26 与 A 侧对齐）：测试 Key 按原样入库，
// 列名仍为 test_api_key_enc（历史命名）。加密层已随 A 侧重构移除，
// 因此这里不再做封装/解密；安全改进见交接文档的待办项。
type SupplierSubmissionService struct {
	store   *supplypg.SubmissionStore
	starter TestJobStarter
	clock   func() time.Time
	// simulate + manual 是 UAT-001 的兜底通道（test_platform.simulate，默认关闭）：
	// 没有真实测试平台时，供应商门户的「提交前本地连通模拟」（规则 12：Demo 合法配置默认通过）
	// 产出一条 source=SIMULATED 的 PASS 报告，写同一张 test_report、过同一套提交门禁，
	// 只是把「证据来源」标清楚。内部直连测试与运营测试仍必须真发请求（规则 11），不走这里。
	simulate bool
	manual   *supplypg.ManualTestStore
}

// NewSupplierSubmissionService 构造服务。
func NewSupplierSubmissionService(store *supplypg.SubmissionStore, starter TestJobStarter, manual *supplypg.ManualTestStore, simulate bool, clock func() time.Time) *SupplierSubmissionService {
	if clock == nil {
		clock = time.Now
	}
	return &SupplierSubmissionService{store: store, starter: starter, manual: manual, simulate: simulate, clock: clock}
}

// now 取当前时间（测试可注入）。
func (s *SupplierSubmissionService) now() time.Time {
	if s == nil || s.clock == nil {
		return time.Now()
	}
	return s.clock()
}

// ---- DTO（字段名与前端 supplierSubmissions.types.ts 严格一致）----

type submissionTestDTO struct {
	Category string `json:"category"`
	Status   string `json:"status"`
	Tested   bool   `json:"tested"`
	Passed   bool   `json:"passed"`
	// Verdict 是平台给出的判定（pass / pass_with_warnings / fail）。
	// 压力测试没有判定，留空——前端据此区分"未通过"和"已完成但无判定"。
	Verdict string `json:"verdict,omitempty"`
	// Stale=true 表示测试目标已变化（改了地址/Key/模型），该结果不再有效。
	Stale    bool   `json:"stale,omitempty"`
	JobID    string `json:"job_id,omitempty"`
	ReportID string `json:"report_id,omitempty"`
	// Failure 是平台中止原因（无报告时给供应商看，别再只显示"未提供结论"）。
	Failure      string  `json:"failure,omitempty"`
	ConnectionMS *string `json:"connection_ms"`
	RPS          *string `json:"rps"`
	TPS          *string `json:"tps"`
}

type submissionRowDTO struct {
	Protocols         []tpdomain.Protocol `json:"protocols,omitempty"`
	ClientRowID       string              `json:"client_row_id,omitempty"`
	ResourceType      string              `json:"resource_type,omitempty"`
	APIKeyConfigured  bool                `json:"test_api_key_configured"`
	ID                string              `json:"id"`
	InterfaceModelID  string              `json:"interface_model_id"`
	StandardModelID   string              `json:"standard_model_id"`
	StandardModelName string              `json:"standard_model_name"`
	OfficialID        string              `json:"official_id"`
	Coefficient       string              `json:"coefficient"`
	TestBaseURL       string              `json:"test_base_url"`
	// TestConfigGroupID / Name / Enabled 是「准入配置组」列（000052）。
	// ID 用字符串（与其它 ID 字段一致，避免 JS 精度问题）；未挂组时为空串。
	TestConfigGroupID      string `json:"test_config_group_id"`
	TestConfigGroupName    string `json:"test_config_group_name"`
	TestConfigGroupEnabled bool   `json:"test_config_group_enabled"`
	// ParticipateTest 是压力测试勾选（原型「压力测试」列）。
	ParticipateTest bool `json:"participate_test"`
	// ResourceID 是该行指向的已接入资源（改价/上下架申请）；模型新增审批前为空串。
	// 供应商侧要能对上「这条申请改的是哪个已接入模型」，不给前端就只能靠模型名猜。
	ResourceID string `json:"resource_id"`
	// SupplementRequired 表示该行已提交但仍未通过（原型「待补」）。
	SupplementRequired bool   `json:"supplement_required"`
	RowStatus          string `json:"row_status"`
	// ProbeStatus 是**提交时**的连通性探测结果（PASS/FAIL/空串=未探测），
	// 与下面基于平台测试任务的 connectivity_tested 不是一回事。
	ProbeStatus string `json:"probe_status"`
	ProbeNote   string `json:"probe_note"`
	// ConnectivityState 是**唯一权威**的连通性结论：PASS / FAIL / TESTING / NOT_TESTED。
	// 由平台任务 verdict 与申报行状态共同决定，前端不要再用 job.passed / report_id 自行推断
	// （2026-11-25：两处推断口径不一致，导致"平台无法判定"却显示通过）。
	ConnectivityState string `json:"connectivity_state"`
	// ConnectivityStatus 为数据库中的连通性状态（PASS/FAIL/STALE/空），
	// 前端直接显示它，不再做任何推断（2026-11-25 用户要求）。
	ConnectivityStatus string             `json:"connectivity_status"`
	Decision           string             `json:"decision"`
	DecidedAt          string             `json:"decided_at"`
	DecidedByName      string             `json:"decided_by_name"`
	ConnectivityTested bool               `json:"connectivity_tested"`
	ConnectivityPassed bool               `json:"connectivity_passed"`
	StressTested       bool               `json:"stress_tested"`
	StressPassed       bool               `json:"stress_passed"`
	ConnectivityJob    *submissionTestDTO `json:"connectivity_job,omitempty"`
	StressJob          *submissionTestDTO `json:"stress_job,omitempty"`
}

type submissionPermissionsDTO struct {
	CanEdit     bool `json:"can_edit"`
	CanSubmit   bool `json:"can_submit"`
	CanWithdraw bool `json:"can_withdraw"`
}

type submissionDTO struct {
	ID            string `json:"id"`
	SubmissionNo  string `json:"submission_no"`
	SubmitterName string `json:"submitter_name"`
	Region        string `json:"region"`
	RowCount      int    `json:"row_count"`
	// Result 是批次结果派生（2026-11）：通过 / 部分通过 / 不通过 / 进行中。
	Result     string   `json:"result"`
	ModelNames []string `json:"model_names"`
	// UntestedModelCount 是「还没有连通结果」的行数：提交放行时给审批侧看覆盖有多薄。
	UntestedModelCount int `json:"untested_model_count"`
	// PendingRowCount 是「提交后仍未通过」的行数，前端用于显示"待补 N 个"。
	PendingRowCount       int                      `json:"pending_row_count"`
	Kind                  string                   `json:"kind"`
	Status                string                   `json:"status"`
	Revision              string                   `json:"revision"`
	Reason                string                   `json:"reason"`
	PublicRejectionReason string                   `json:"public_rejection_reason,omitempty"`
	Rows                  []submissionRowDTO       `json:"rows"`
	Permissions           submissionPermissionsDTO `json:"permissions"`
	CreatedAt             time.Time                `json:"created_at"`
	UpdatedAt             time.Time                `json:"updated_at"`
	SubmittedAt           *time.Time               `json:"submitted_at"`
}

type submissionWriteRow struct {
	ClientRowID      string `json:"client_row_id"`
	ResourceType     string `json:"resource_type"`
	BaseURL          string `json:"base_url"`
	APIKey           string `json:"api_key"`
	ID               string `json:"id"`
	ParticipateTest  bool   `json:"participate_test"`
	InterfaceModelID string `json:"interface_model_id"`
	StandardModelID  string `json:"standard_model_id"`
	Coefficient      string `json:"coefficient"`
	// 只有历史组模式的申报仍用组 ID。
	TestConfigGroupID string `json:"test_config_group_id"`
	// ResourceID 是改价 / 上下架申请指向的已接入资源（供应商门户只认自己名下的）。
	ResourceID string `json:"resource_id"`
	// 整单保存沿用申报行的字段名，也兼容单行接口的 base_url / api_key。
	TestBaseURL string           `json:"test_base_url"`
	TestAPIKey  string           `json:"test_api_key"`
	Protocols   *[]protocolInput `json:"protocols"`
}

type submissionWrite struct {
	Kind             string               `json:"kind"`
	ExpectedRevision string               `json:"expected_revision"`
	Reason           string               `json:"reason"`
	Rows             []submissionWriteRow `json:"rows"`
}

// ---- handler ----

type supplierSubmissionHandler struct {
	svc             *SupplierSubmissionService
	protocolCatalog ProtocolCatalogPort
}

// 前端测试类别 ↔ 平台门类。映射必须留在 API 边界：平台只认 baseline/stress。
// 2026-11-25：平台已下线 baseline/comprehensive 的连通性口径，统一走 protocolprobe。
// 之前这里映射成 "baseline"，Category.Valid() 不认 → 报"发起测试的参数不完整"。
var submissionCategoryToPlatform = map[string]string{"CONNECTIVITY": "protocolprobe", "STRESS": "stress"}
var platformCategoryToSubmission = map[string]string{"baseline": "CONNECTIVITY", "comprehensive": "CONNECTIVITY", "protocolprobe": "CONNECTIVITY", "stress": "STRESS"}

// 压测时长：发单参数与页面上的「约需多久」共用这一组常量，别在两处各写一个数字。
var (
	stressDuration = 30 * time.Second
	stressWarmup   = 5 * time.Second
	// baselineETASeconds 是连通性测试的经验耗时：几秒级，给个保守值让页面有预期。
	baselineETASeconds = 10
)

func durationParam(d time.Duration) string { return strconv.Itoa(int(d.Seconds())) + "s" }

// testCategoryETA 返回该类测试的预估耗时（秒），供页面显示「约需 35 秒」。
func testCategoryETA(category string) int {
	if category == "STRESS" {
		return int((stressDuration + stressWarmup).Seconds())
	}
	return baselineETASeconds
}

func (h *supplierSubmissionHandler) supplierID(c *gin.Context) (int64, bool) {
	op := middleware.OperatorFrom(c)
	if op == nil || op.OperatorType != "SUPPLIER" || op.OperatorID <= 0 {
		response.Error(c, apperr.ErrUnauthorized)
		return 0, false
	}
	return op.OperatorID, true
}

func (h *supplierSubmissionHandler) list(c *gin.Context) {
	supplierID, ok := h.supplierID(c)
	if !ok {
		return
	}
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	size, _ := strconv.Atoi(c.DefaultQuery("size", "10"))
	if page < 1 || size < 1 || size > 100 {
		response.Error(c, apperr.ErrInvalidParams)
		return
	}
	filter := supplypg.SubmissionFilter{
		Status: filterQueryValues(c, "status"), Kind: filterQueryValues(c, "kind"),
		Company: filterQueryValues(c, "company"), ModelType: filterQueryValues(c, "model_type"),
		Region: filterQueryValues(c, "region"), Submitter: filterQueryValues(c, "submitter"),
	}
	headers, total, err := h.svc.store.Page(c.Request.Context(), supplierID, filter, page, size)
	if err != nil {
		writeSubmissionError(c, err)
		return
	}
	ids := make([]int64, 0, len(headers))
	for _, item := range headers {
		ids = append(ids, item.ID)
	}
	rows, err := h.svc.store.Rows(c.Request.Context(), ids)
	if err != nil {
		writeSubmissionError(c, err)
		return
	}

	list := make([]submissionDTO, 0, len(headers))
	for _, header := range headers {
		list = append(list, buildSubmissionDTO(header, rows[header.ID]))
	}
	response.Success(c, gin.H{"list": list, "total": total, "page": page, "size": size})
}

// filterQueryValues 读多值筛选参数。
//
// 原型筛选项是勾选框（可多选），前端用逗号拼接传过来；
// 同时也接受重复参数（?status=A&status=B），方便直接调接口的人。
func filterQueryValues(c *gin.Context, key string) []string {
	raw := c.QueryArray(key)
	if len(raw) == 0 {
		if single := c.Query(key); single != "" {
			raw = []string{single}
		}
	}
	values := make([]string, 0, len(raw))
	for _, item := range raw {
		for _, piece := range strings.Split(item, ",") {
			if trimmed := strings.TrimSpace(piece); trimmed != "" {
				values = append(values, trimmed)
			}
		}
	}
	return values
}

func (h *supplierSubmissionHandler) detail(c *gin.Context) {
	supplierID, ok := h.supplierID(c)
	if !ok {
		return
	}
	id, err := positiveID(c.Param("id"))
	if err != nil {
		response.Error(c, apperr.ErrInvalidParams)
		return
	}
	h.respondWithDTO(c, supplierID, id)
}

func (h *supplierSubmissionHandler) restartModelSubmission(c *gin.Context) {
	supplierID, ok := h.supplierID(c)
	if !ok {
		return
	}
	sourceID, err := positiveID(c.Param("id"))
	if err != nil {
		response.Error(c, apperr.ErrInvalidParams)
		return
	}
	region, ready := h.modelSubmissionDeploymentNode(c, supplierID)
	if !ready {
		return
	}
	accountID := middleware.OperatorFrom(c).AccountID
	id, err := h.svc.store.RestartModelSubmission(c.Request.Context(), supplierID, accountID, sourceID, region)
	if err != nil {
		writeSubmissionError(c, err)
		return
	}
	response.Success(c, gin.H{"id": strconv.FormatInt(id, 10)})
}

func (h *supplierSubmissionHandler) modelOptions(c *gin.Context) {
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	size, _ := strconv.Atoi(c.DefaultQuery("size", "20"))
	if page < 1 || size < 1 || size > 100 {
		response.Error(c, apperr.ErrInvalidParams)
		return
	}
	options, total, err := h.svc.store.ModelOptions(c.Request.Context(), c.Query("keyword"), page, size)
	if err != nil {
		writeSubmissionError(c, err)
		return
	}
	list := make([]gin.H, 0, len(options))
	for _, option := range options {
		list = append(list, gin.H{
			"id": strconv.FormatInt(option.ID, 10), "name": option.Name,
			"official_id": option.OfficialID, "company": option.Company,
		})
	}
	response.Success(c, gin.H{"list": list, "total": total, "page": page, "size": size})
}

// filterOptions 返回列表筛选项（按该供应商已有数据收窄）。
func (h *supplierSubmissionHandler) filterOptions(c *gin.Context) {
	supplierID, ok := h.supplierID(c)
	if !ok {
		return
	}
	option, err := h.svc.store.FilterOptions(c.Request.Context(), supplierID)
	if err != nil {
		writeSubmissionError(c, err)
		return
	}
	response.Success(c, gin.H{
		"companies": option.Companies, "model_types": option.ModelTypes,
		"regions": option.Regions, "submitters": option.Submitters,
		"statuses": []string{submissionDraft, submissionPendingTest, submissionPending,
			submissionApproved, submissionRejected, submissionWithdrawn},
		"kinds": []string{submissionKindModelNew, submissionKindPriceChange, submissionKindOffline, submissionKindOnline},
	})
}

func (h *supplierSubmissionHandler) create(c *gin.Context) {
	supplierID, ok := h.supplierID(c)
	if !ok {
		return
	}
	var body submissionWrite
	if err := c.ShouldBindJSON(&body); err != nil {
		response.Error(c, apperr.ErrInvalidParams)
		return
	}
	kind := strings.TrimSpace(body.Kind)
	switch kind {
	case submissionKindModelNew, submissionKindPriceChange, submissionKindOffline, submissionKindOnline:
	default:
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "kind 只支持 MODEL_NEW / PRICE_CHANGE / OFFLINE / ONLINE", 400))
		return
	}
	var region string
	var rows []supplypg.SubmissionRowInput
	if appliedSubmissionKinds(kind) {
		// 改价 / 上下架：行是「已接入资源」，节点由资源决定（同一申请必须同节点）。
		var builtRegion string
		var built bool
		if rows, builtRegion, built = h.buildAppliedRows(c, supplierID, kind, body.Rows); !built {
			return
		}
		region = builtRegion
	} else {
		var ready bool
		region, ready = h.modelSubmissionDeploymentNode(c, supplierID)
		if !ready {
			return
		}
	}
	if region != "CN" && region != "OVERSEAS" {
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "region 只支持 CN / OVERSEAS", 400))
		return
	}
	if kind == submissionKindModelNew {
		h.saveConfiguredDraft(c, supplierID, 0, 0, region, body)
		return
	}
	id, err := h.svc.store.CreateDraft(c.Request.Context(), supplierID, kind, region, strings.TrimSpace(body.Reason), rows)
	if err != nil {
		writeSubmissionError(c, err)
		return
	}
	// 返回完整 DTO：前端保存后的 normalizeSaved 直接读 dto.rows，只回 id 会让页面崩。
	if !h.respondWithDTO(c, supplierID, id) {
		return
	}
}

// buildAppliedRows 构建「针对已接入资源」的申报行（改价 / 下架 / 上架）。
//
// 为什么这些类型不能复用 buildRows：那条路径要求每行挂准入配置组、按组回填 URL/Key，
// 是给「模型新增」跑连通性测试用的；改价与上下架沿用资源已有的测试记录，不重新测试，
// 强塞配置组只会逼供应商去建一个不相关的组。
//
// 归属校验在这里做（供应商门户不挂 RequirePerm）：resource_id 只能落在本主体名下，
// 别人的资源一律按「不存在」处理，不给出「存在但不是你的」这种可探测的差异。
func (h *supplierSubmissionHandler) buildAppliedRows(c *gin.Context, supplierID int64, kind string, input []submissionWriteRow) ([]supplypg.SubmissionRowInput, string, bool) {
	ctx := c.Request.Context()
	if len(input) == 0 {
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "请至少选择一个已接入资源", 400))
		return nil, "", false
	}
	rows := make([]supplypg.SubmissionRowInput, 0, len(input))
	resourceIDs := make([]int64, 0, len(input))
	seen := make(map[int64]bool, len(input))
	region := ""
	for _, item := range input {
		resourceID, err := positiveID(strings.TrimSpace(item.ResourceID))
		if err != nil {
			response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "resource_id 必填（改价/上下架只能针对已接入资源）", 400))
			return nil, "", false
		}
		if seen[resourceID] {
			response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "同一个资源不能在本次申请里重复出现", 400))
			return nil, "", false
		}
		seen[resourceID] = true
		fact, err := h.svc.store.ResourceFact(ctx, supplierID, resourceID)
		if err != nil {
			writeSubmissionError(c, err)
			return nil, "", false
		}
		if status, msg := appliedResourceRejection(kind, fact); status != 0 {
			code := apperr.ErrIdempotency.Code // 409：状态/资料类冲突，换状态或补齐后能过
			if status == 400 {
				code = apperr.ErrInvalidParams.Code
			}
			response.Error(c, apperr.New(code, msg, status))
			return nil, "", false
		}
		if region == "" {
			region = fact.Region
		} else if fact.Region != region {
			response.Error(c, apperr.New(apperr.ErrInvalidParams.Code,
				"同一次申请的资源必须部署在同一节点（CN / OVERSEAS）", 400))
			return nil, "", false
		}
		supplierModel := fact.SupplierModelID
		if v := strings.TrimSpace(item.InterfaceModelID); v != "" {
			supplierModel = v
		}
		if supplierModel == "" {
			response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "接口模型 ID 不能为空", 400))
			return nil, "", false
		}
		coefficient := fact.Coefficient
		if kind == submissionKindPriceChange {
			amount, err := parsePurchaseCoefficient(item.Coefficient)
			if err != nil {
				response.Error(c, apperr.New(apperr.ErrInvalidParams.Code,
					"新采购系数必须是大于 0 且不超过 1 的数字，最多 4 位小数", 400))
				return nil, "", false
			}
			coefficient = amount
		}
		rows = append(rows, supplypg.SubmissionRowInput{
			StandardModelID: fact.StandardModelID, SupplierModelName: supplierModel,
			Coefficient: coefficient, ResourceID: resourceID,
		})
		resourceIDs = append(resourceIDs, resourceID)
	}
	// 未结申请互斥（原型 b4Conflict）：改价只跟改价互斥，上下架两种互斥。
	conflictKinds := []string{submissionKindPriceChange}
	if kind != submissionKindPriceChange {
		conflictKinds = []string{submissionKindOffline, submissionKindOnline}
	}
	open, err := h.svc.store.OpenAppliedResourceIDs(ctx, supplierID, conflictKinds, resourceIDs)
	if err != nil {
		writeSubmissionError(c, err)
		return nil, "", false
	}
	if len(open) > 0 {
		conflicts := make([]string, 0, len(open))
		for id := range open {
			conflicts = append(conflicts, "#"+strconv.FormatInt(id, 10))
		}
		sort.Strings(conflicts)
		response.Error(c, apperr.New(apperr.ErrIdempotency.Code,
			"所选资源还有未办结的同类申请（资源 "+strings.Join(conflicts, "、")+"），请等原申请办完后再提交", 409))
		return nil, "", false
	}
	return rows, region, true
}

// appliedResourceRejection 判定「这条资源能不能发起该类申请」，返回 (HTTP 状态, 原因)。
// 返回 0 表示放行。
//
// 原型 b4PortalPriceAvailable 是四段：未归档 + 状态 + 有采购价 + 无未结同类申请。
// 前两段与「有采购价」在这里判（只依赖资源事实），最后一段要查库，在调用方随后做。
//
// 「未归档」在目标模型里的等价物：resource 没有 archived 列，客户侧的归档在
// customer_resource_link.archived。口径取保守的一侧——**该资源名下的客户绑定如果
// 全都已归档**，说明这个来源在客户侧已经退役（客户不再用它），此时再提改价/下架
// 只会产生一条无人承接的申请，直接拒掉让人重新接入；从未绑定过客户的资源照常放行。
func appliedResourceRejection(kind string, fact *supplypg.SubmissionResourceFact) (int, string) {
	if fact == nil {
		return 400, "资源不存在"
	}
	id := fact.ID
	if !fact.EverAdmitted {
		return 400, fmt.Sprintf("资源 #%d 尚未成功接入，不能发起申请", id)
	}
	if fact.OpenLinks == 0 && fact.ArchivedLinks > 0 {
		return 409, fmt.Sprintf("资源 #%d 的客户绑定已全部归档，来源已退役，请重新接入后再申请", id)
	}
	amount, err := decimal.NewFromString(strings.TrimSpace(fact.Coefficient))
	if err != nil || amount.LessThanOrEqual(decimal.Zero) {
		return 409, fmt.Sprintf("资源 #%d 没有有效采购价，改价/上下架都无意义，请先维护采购系数", id)
	}
	switch kind {
	case submissionKindPriceChange:
		// 只有正常/已下架的资源能改价。
		if fact.State != "ADMITTED" && fact.State != "OFFLINE" {
			return 409, fmt.Sprintf("资源 #%d 当前状态不支持改价", id)
		}
	case submissionKindOffline:
		if fact.State != "ADMITTED" {
			return 409, fmt.Sprintf("资源 #%d 不是正常状态，不能申请下架", id)
		}
	case submissionKindOnline:
		if fact.State != "OFFLINE" {
			return 409, fmt.Sprintf("资源 #%d 不是已下架状态，不能申请上架", id)
		}
	}
	return 0, ""
}

// parsePurchaseCoefficient 校验并规范化采购系数：>0、≤1、最多 4 位小数（numeric(8,4)）。
func parsePurchaseCoefficient(raw string) (string, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", errors.New("empty")
	}
	amount, err := decimal.NewFromString(value)
	if err != nil || amount.LessThanOrEqual(decimal.Zero) || amount.GreaterThan(decimal.NewFromInt(1)) {
		return "", errors.New("out of range")
	}
	if amount.Exponent() < -4 {
		return "", errors.New("too precise")
	}
	return amount.StringFixed(4), nil
}

func (h *supplierSubmissionHandler) update(c *gin.Context) {
	supplierID, ok := h.supplierID(c)
	if !ok {
		return
	}
	id, err := positiveID(c.Param("id"))
	if err != nil {
		response.Error(c, apperr.ErrInvalidParams)
		return
	}
	// 改价 / 上下架是「一次性申请」：被驳回或撤回后重新发起，不在原单上改
	// （原型 b4Resubmit 对这类单子也是重开表单，不是原地编辑）。
	header, err := h.svc.store.Get(c.Request.Context(), supplierID, id)
	if err != nil {
		writeSubmissionError(c, err)
		return
	}
	if appliedSubmissionKinds(header.Kind) {
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "该类型申请不支持修改，请撤回后重新提交", 400))
		return
	}
	var body submissionWrite
	if err := c.ShouldBindJSON(&body); err != nil {
		response.Error(c, apperr.ErrInvalidParams)
		return
	}
	expected, err := positiveID(strings.TrimSpace(body.ExpectedRevision))
	if err != nil {
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "expected_revision 必填", 400))
		return
	}
	h.saveConfiguredDraft(c, supplierID, id, expected, header.Region, body)
}

func (h *supplierSubmissionHandler) modelSubmissionDeploymentNode(c *gin.Context, supplierID int64) (string, bool) {
	node, err := h.svc.store.SupplierDeploymentNode(c.Request.Context(), supplierID)
	if err != nil {
		writeSubmissionError(c, err)
		return "", false
	}
	if node != "CN" && node != "OVERSEAS" {
		rowConfigInvalid(c, "开户部署节点待核对，确认后才能发起模型新增申报。")
		return "", false
	}
	return node, true
}

func (h *supplierSubmissionHandler) submit(c *gin.Context) {
	supplierID, ok := h.supplierID(c)
	if !ok {
		return
	}
	submissionID, err := positiveID(c.Param("id"))
	if err != nil {
		response.Error(c, apperr.ErrInvalidParams)
		return
	}
	ctx := c.Request.Context()
	// 价格变更没有"测试覆盖"语义（只调系数，不换受测目标），门禁只对模型新增生效。
	header, err := h.svc.store.Get(ctx, supplierID, submissionID)
	if err != nil {
		writeSubmissionError(c, err)
		return
	}
	if header.Kind == submissionKindModelNew {
		if !h.passedSubmissionConnectivity(c, supplierID, submissionID) {
			return
		}
	}
	submitter, _ := h.svc.store.SubmitterName(ctx, supplierID)
	// 原型：提交即「待审批」。PENDING_TEST 只留给改造前的历史数据。
	h.transition(c, []string{submissionDraft, submissionRejected, submissionWithdrawn, submissionPendingTest},
		submissionPending, true, submitter)
}

func (h *supplierSubmissionHandler) passedSubmissionConnectivity(c *gin.Context, supplierID, submissionID int64) bool {
	blocked, err := h.svc.store.RowsNotPassedConnectivity(c.Request.Context(), supplierID, submissionID)
	if err != nil {
		response.Error(c, apperr.New(apperr.ErrSystem.Code, "无法校验连通性结果，请稍后重试", apperr.ErrSystem.Status))
		return false
	}
	if len(blocked) > 0 {
		response.Error(c, apperr.New(apperr.ErrIdempotency.Code,
			fmt.Sprintf("还有 %d 个模型未通过连通性测试（%s），请先完成连通性测试再提交", len(blocked), strings.Join(blocked, "、")), 409))
		return false
	}
	return true
}

func (h *supplierSubmissionHandler) withdraw(c *gin.Context) {
	h.transition(c, []string{submissionPending, submissionPendingTest}, submissionWithdrawn, false, "")
}

func (h *supplierSubmissionHandler) transition(c *gin.Context, from []string, to string, markSubmitted bool, submitterName string) {
	supplierID, ok := h.supplierID(c)
	if !ok {
		return
	}
	id, err := positiveID(c.Param("id"))
	if err != nil {
		response.Error(c, apperr.ErrInvalidParams)
		return
	}
	var body struct {
		ExpectedRevision string `json:"expected_revision"`
	}
	_ = c.ShouldBindJSON(&body)
	expected, err := positiveID(strings.TrimSpace(body.ExpectedRevision))
	if err != nil {
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "expected_revision 必填", 400))
		return
	}
	accountID := int64(0)
	if op := middleware.OperatorFrom(c); op != nil {
		accountID = op.AccountID
	}
	revision, err := h.svc.store.Transition(c.Request.Context(), supplierID, id, expected, from, to, markSubmitted, submitterName, accountID)
	if err != nil {
		writeSubmissionError(c, err)
		return
	}
	response.Success(c, gin.H{"id": strconv.FormatInt(id, 10), "revision": strconv.FormatInt(revision, 10), "status": to})
}

// rowTest 是「参与测试 / 查测试进度」入口。
// 一期依赖尚未合入的测试平台分支，这里明确回 503——
// 不能回 404：前端会把 404 翻译成"数据不存在或当前账号不可见"，更难排查。
// 发起测试时的两类凭据错误，供 handler 翻译成明确文案。
var errCredentialMissing = errors.New("test credential missing")

// 单行测试的结果动作。
const (
	actionStarted     = "STARTED"
	actionSkipped     = "SKIPPED"
	actionRetried     = "RETRIED"
	actionNotSelected = "NOT_SELECTED"
	actionFailed      = "FAILED"
)

func (h *supplierSubmissionHandler) startRowTest(ctx context.Context, supplierID, submissionID, rowID int64,
	platformCategory, idempotencyKey string) (string, string, error) {
	row, err := h.svc.store.TestRow(ctx, supplierID, submissionID, rowID)
	if err != nil {
		return "", actionFailed, err
	}
	switch row.SubmissionStatus {
	case submissionDraft, submissionPendingTest:
	default:
		return "", actionFailed, supply.ErrRevisionConflict
	}
	// 压力测试只测勾选行（原型「压力测试」列）。
	if platformCategory == "stress" && !row.ParticipateTest {
		return "", actionNotSelected, nil
	}
	// 000052：URL/Key 取**该行所挂配置组**的当前值；行上的两列只是快照。
	// 组被停用也允许发单（在途申报不能被卡死），只在 UI 上标注。
	baseURL, apiKey := supplypg.CredentialForTest(&supplypg.SupplierTestCredential{BaseURL: row.EffectiveBaseURL, APIKey: row.EffectiveAPIKey})
	if strings.TrimSpace(baseURL) == "" {
		return "", actionFailed, errCredentialMissing
	}
	// demo 目标由 CredentialForTest 补占位 Key；其余目标必须真有 Key。
	if strings.TrimSpace(apiKey) == "" {
		return "", actionFailed, errCredentialMissing
	}
	// 本次发单的指纹按当前主体凭据现算：改了凭据就该能重测，旧结果也随之失效。
	// 协议选择（000087）同样参与：改了勾选或路径 → 指纹变 → 旧证据自动 stale，
	// 与原型 phase1Bump 的语义一致，不另造失效机制。
	signature := tpdomain.ProtocolSignature(row.EffectiveProtocols)
	signature += ":" + row.Region
	fingerprint := tpdomain.TargetFingerprint(row.StandardModelID, row.SupplierModelName, baseURL, apiKey, signature)
	resourceID, err := h.svc.store.EnsureTestResource(ctx, row)
	if err != nil {
		return "", actionFailed, err
	}
	if jobID, skip := shouldSkipRetest(row, platformCategory, fingerprint); skip {
		return jobID, actionSkipped, nil
	}
	hadJob := (platformCategory == "stress" && row.StressJobID != nil) || (platformCategory != "stress" && row.TestJobID != nil)
	params := map[string]any(nil)
	if platformCategory == "protocolprobe" {
		// 连通性改用平台专属门类（2026-11-21）：逐协议最小请求、按报文体判 PASS/FAIL。
		params = map[string]any{"engine": "reference-protocolprobe-v1", "concurrency": 2}
		// 供应商自己勾的协议（000087，任务 23）：不传 = 平台默认探 3 条
		// （openai-chat / openai-responses / anthropic-messages）。
		// 纯 OpenAI 通道碰到默认里的 /v1/messages 会被中转站 403，汇总结论变「无法判定」，
		// 而 verdictOK 只认 pass —— 那一行就永远提交不了。这条就是为此加的。
		// ⚠️ probes 必须是**对象数组**，传字符串数组平台直接 400。
		if probes := tpdomain.Probes(row.EffectiveProtocols); len(probes) > 0 {
			params["probes"] = probes
		}
	}
	if platformCategory == "stress" {
		// 压测参数只认平台模板；取不到就报错，绝不静默退回硬编码参数
		// （2026-11-25：兜底参数 30s/并发1 让 GLM 测出 0/0，还让人误以为用了模板）。
		if len(StressTemplateParams) == 0 {
			return "", actionFailed, tpdomain.ErrNotConfigured
		}
		params = cloneStressParams()
	}
	// UAT-001：simulate 打开且平台未接入时，产出一条 SIMULATED 证据（默认关闭，线上必须关）。
	if h.svc.simulate && h.svc.manual != nil && h.svc.starter == nil {
		reportID, simErr := h.svc.manual.RecordSimulated(ctx, rowID, resourceID, "pass",
			"Demo simulate：本地未接测试平台，按规则 12「合法配置默认通过」模拟（非真实连通）")
		if simErr != nil {
			return "", actionFailed, simErr
		}
		return strconv.FormatInt(reportID, 10), actionStarted, nil
	}
	result, err := h.svc.starter.Start(ctx, tpdomain.CreateCommand{
		Source:            "SUPPLIER",
		ResourceID:        strconv.FormatInt(resourceID, 10),
		TargetFingerprint: fingerprint,
		ActorID:           strconv.FormatInt(supplierID, 10),
		Category:          tpdomain.Category(platformCategory),
		Owner:             row.SupplierName,
		Target: tpdomain.Target{
			// 探测供应商网关时使用申报行上的接口模型 ID，历史行缺省时回落到目录 ID。
			Model: modelForTest(baseURL, row.SupplierModelName, row.OfficialID),
			// protocolprobe 要求 target.protocol 留空（平台按探针行自己决定鉴权头），
			// 之前这里无条件写 "openai"，导致提交时的任务被平台 40001 拒绝、直接 FAILED，
			// 于是"平台上看不到任务"（2026-11-23 实测：内部补测不传 Protocol 就能成功）。
			BaseURL: baseURL, Protocol: protocolForCategory(platformCategory), APIKey: apiKey,
		},
		Params:         params,
		IdempotencyKey: idempotencyKey,
	})
	if err != nil {
		return "", actionFailed, err
	}
	jobID, err := positiveID(result.LocalJobID)
	if err != nil {
		return "", actionFailed, err
	}
	if err := h.svc.store.AttachConfiguredConnectivity(ctx, row, jobID, fingerprint); err != nil {
		return "", actionFailed, err
	}
	if result.Deduplicated {
		return result.LocalJobID, actionSkipped, nil
	}
	if hadJob {
		return result.LocalJobID, actionRetried, nil
	}
	return result.LocalJobID, actionStarted, nil
}

// shouldSkipRetest 判断该行这一类测试能否跳过。
//
// 规则（对齐任务书「同一受测配置一次有效测试；配置变化后可重测」）：
//   - 无任务 → 不跳过
//   - 有任务且指纹与当前行一致：
//     排队/运行中 → 跳过（避免重复建任务）
//     已终态且已有报告 → 跳过（结果有效，含不达标）
//     已终态但没有报告（工具异常）→ 重测
//   - 指纹不一致（改了地址/Key/模型）→ 重测
//
// 判「有没有结果」看的是**报告是否存在**，不是 verdict 是否非空。
// 压力测试本来就没有 verdict（只有 RPS/TPS），按 verdict 判会把每一次
// 已完成的压测都当成工具异常，于是每点一次「发起测试」就重跑一轮
// ——2026-10-28 实测：一条申报单在 4 分钟里跑出 5 个压测任务。
//
// currentFingerprint 是按**主体当前凭据**算出来的指纹（000046）。
// 不能再用行上的 test_fingerprint 比：那是上一次写入的快照，
// 凭据改了它不会自己变，会导致"改了凭据还不让重测"。
//
// 旧实现是"有任务就跳过"，导致改了配置也永远不能重测。
func shouldSkipRetest(row *supplypg.TestRow, platformCategory, currentFingerprint string) (string, bool) {
	var jobID *int64
	var status, jobFingerprint string
	var hasReport bool
	if platformCategory == "stress" {
		jobID, status, jobFingerprint, hasReport = row.StressJobID, row.StressJobStatus, row.StressJobFingerprint, row.StressJobHasReport
	} else {
		jobID, status, jobFingerprint, hasReport = row.TestJobID, row.TestJobStatus, row.TestJobFingerprint, row.TestJobHasReport
	}
	if jobID == nil {
		return "", false
	}
	id := strconv.FormatInt(*jobID, 10)
	if currentFingerprint != "" && jobFingerprint != "" && currentFingerprint != jobFingerprint {
		return id, false // 配置变了：允许重测
	}
	if !isTerminalStatus(status) {
		return id, true // 排队/运行中
	}
	if hasReport {
		// 2026-11-25：原来"有报告就跳过"把"未通过要重测"也挡了——
		// 按组测完再点一键，一条任务都不发。现在只有 PASS 才跳过。
		if platformCategory == "stress" {
			return id, true // 压测平台不给 verdict，保持原口径
		}
		verdict := strings.ToLower(strings.TrimSpace(row.TestJobVerdict))
		if verdict == "pass" || verdict == "pass_with_warnings" {
			return id, true
		}
		return id, false // fail / inconclusive / 空：允许重测
	}
	return id, false // 终态但没有报告：工具异常，重试
}

// demoTestModel 是测试平台 demo 模式内置的模型名。
//
// demo 目标使用测试平台内置的模型名。
const demoTestModel = "demo/deepseek-v4"

// modelForTest preserves the model ID entered for the supplier gateway, apart from surrounding whitespace.
func modelForTest(baseURL, interfaceModelID, officialID string) string {
	if strings.EqualFold(strings.TrimSpace(baseURL), "demo") {
		return demoTestModel
	}
	if model := strings.TrimSpace(interfaceModelID); model != "" {
		return model
	}
	return strings.TrimSpace(officialID)
}

// writeRowTestError 统一翻译单行/批量测试的错误。
func writeRowTestError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, errCredentialMissing):
		// 000046：凭据是主体级，缺了就是「还没登记」，不是「这一行没填」。
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "请先在申报页登记本主体的测试接口 URL 与 API Key", 400))
	case errors.Is(err, tpdomain.ErrUnreachable):
		// 没连内网 / 网关拦了：把原因直接告诉供应商，别让他们反复点。
		// 这种情况一个本地任务都不该建（探测在建单之前），所以重试不会被去重挡。
		response.Error(c, apperr.New(apperr.ErrSystem.Code, "连不上测试平台，请确认已连接公司内网后重试", 503))
	case errors.Is(err, tpdomain.ErrNotConfigured):
		response.Error(c, apperr.New(apperr.ErrSystem.Code, "测试平台未接入", 503))
	case errors.Is(err, tpdomain.ErrInvalidCommand):
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "发起测试的参数不完整", 400))
	case err != nil:
		var apiErr *tpinfra.APIError
		if errors.As(err, &apiErr) {
			// 平台明确拒绝时把原因带出去，不再笼统报"系统错误"。
			response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "测试平台拒绝： "+apiErr.Error(), 400))
			return
		}
		writeSubmissionError(c, err)
	default:
		writeSubmissionError(c, err)
	}
}

// rowTest 是「参与测试 / 查测试进度」入口（单行）。
func (h *supplierSubmissionHandler) rowTest(c *gin.Context) {
	supplierID, ok := h.supplierID(c)
	if !ok {
		return
	}
	submissionID, err := positiveID(c.Param("id"))
	if err != nil {
		response.Error(c, apperr.ErrInvalidParams)
		return
	}
	rowID, err := positiveID(c.Param("rowId"))
	if err != nil {
		response.Error(c, apperr.ErrInvalidParams)
		return
	}
	rawCategory := c.Query("category")
	if strings.TrimSpace(rawCategory) == "" {
		// 前端发起测试用 POST + body；查进度用 GET + query，两者都支持。
		var body struct {
			Category string `json:"category"`
		}
		_ = c.ShouldBindJSON(&body)
		rawCategory = body.Category
	}
	category, platformCategory, ok := resolveTestCategory(rawCategory)
	if !ok {
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "供应商门户只支持连通性测试（CONNECTIVITY）", 400))
		return
	}
	if category == "STRESS" {
		response.Error(c, apperr.New(apperr.ErrNotFound.Code, "供应商门户不再提供压力测试", 404))
		return
	}
	// 查进度走只读快照，绝不发单。
	// 这条分支原来是直接调 startRowTest：一个 GET 就会去测试平台建任务，
	// 页面上的「刷新结果」于是变成了「又发起一轮压测」（2026-10-28 实测）。
	if c.Request.Method == http.MethodGet {
		h.writeTestSnapshot(c, supplierID, submissionID, rowID, category, platformCategory)
		return
	}
	// UAT-001：平台未接入但开了 Demo 模拟开关时，不放 503，交给 startRowTest 产 SIMULATED 证据。
	if h.svc.starter == nil && !(h.svc.simulate && h.svc.manual != nil) {
		response.Error(c, apperr.New(apperr.ErrSystem.Code, "测试平台未接入", 503))
		return
	}
	jobID, action, err := h.startRowTest(c.Request.Context(), supplierID, submissionID, rowID,
		platformCategory, strings.TrimSpace(c.GetHeader("Idempotency-Key")))
	if err != nil {
		writeRowTestError(c, err)
		return
	}
	// 单行发起也算「发起测试」：未勾选时不能悄悄回 200 说没事发生。
	if action == actionNotSelected {
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "该模型未勾选压力测试，请先勾选后再发起测试", 400))
		return
	}
	response.Success(c, gin.H{
		"job_id": jobID, "category": category, "status": "QUEUED",
		"tested": false, "passed": false, "skipped": action == actionSkipped, "action": action,
	})
}

// testSnapshotDTO 把只读快照整理成前端契约（查进度、批量进度共用）。
// 判定口径与 buildSubmissionDTO 保持一致：终态且未失效才算「测过」。
func testSnapshotDTO(category string, snap supplypg.RowTestSnapshot) gin.H {
	tested := snap.HasJob && isTerminalStatus(snap.Status) && !snap.Stale
	passed := tested && verdictTextOK(snap.Verdict)
	jobID, status := "", snap.Status
	if snap.JobID != nil {
		jobID = strconv.FormatInt(*snap.JobID, 10)
	}
	if status == "" {
		status = "NOT_STARTED"
	}
	// 页面用它算「已用 N 秒」，刷新后不会从 0 重新数。
	startedAt := ""
	if snap.StartedAt != nil {
		startedAt = snap.StartedAt.Format(time.RFC3339)
	}
	return gin.H{
		"job_id": jobID, "category": category, "status": status,
		"tested": tested, "passed": passed, "skipped": false, "action": "QUERY",
		"verdict": snap.Verdict, "stale": snap.Stale,
		"connection_ms": snap.ConnectionMS, "rps": snap.RPS, "tps": snap.TPS,
		"eta_seconds": testCategoryETA(category), "started_at": startedAt,
	}
}

// writeTestSnapshot 回读某一行某一类测试的当前结果，纯读不写。
// 返回结构与发起测试一致，前端可以用同一套 applyTest 落地。
func (h *supplierSubmissionHandler) writeTestSnapshot(c *gin.Context, supplierID, submissionID, rowID int64,
	category, platformCategory string) {
	snap, err := h.svc.store.TestSnapshot(c.Request.Context(), supplierID, submissionID, rowID, platformCategory)
	if err != nil {
		writeSubmissionError(c, err)
		return
	}
	response.Success(c, testSnapshotDTO(category, *snap))
}

// testProgress 批量回读整张单子的测试进度（只读）。
//
// 页面等结果时要每几秒看一眼，逐行调 /rows/:rowId/test 会变成 N 个请求；
// 这里一次返回所有行，前端按 row_id 合并。**绝不能在读路径上发单。**
func (h *supplierSubmissionHandler) testProgress(c *gin.Context) {
	supplierID, ok := h.supplierID(c)
	if !ok {
		return
	}
	submissionID, err := positiveID(c.Param("id"))
	if err != nil {
		response.Error(c, apperr.ErrInvalidParams)
		return
	}
	rows, err := h.svc.store.TestProgress(c.Request.Context(), supplierID, submissionID)
	if err != nil {
		writeSubmissionError(c, err)
		return
	}
	items := make([]gin.H, 0, len(rows))
	for _, row := range rows {
		items = append(items, gin.H{
			"row_id":       strconv.FormatInt(row.RowID, 10),
			"connectivity": testSnapshotDTO("CONNECTIVITY", row.Connectivity),
			"stress":       testSnapshotDTO("STRESS", row.Stress),
		})
	}
	response.Success(c, gin.H{"rows": items})
}

// verdictTextOK 是 verdictOK 的字符串版（快照读出来的是字符串）。
func verdictTextOK(value string) bool {
	return value == "pass" || value == "pass_with_warnings"
}

// batchTests 是「发起测试／异常重试」的唯一入口。
//
// 入参两种写法都支持：
//
//	{"categories":["CONNECTIVITY","STRESS"]}  自动模式（前端单按钮用这个）
//	{"category":"CONNECTIVITY"}               兼容旧调用
//
// 自动模式的语义：所有行做连通；压力只做勾选了 participate_test 的行。
// 已有有效结果或正在跑的行跳过；配置变了或上次工具异常的行重测。
// categories 里含 STRESS 但一行都没勾时直接 400，不发起任何测试。
func (h *supplierSubmissionHandler) batchTests(c *gin.Context) {
	supplierID, ok := h.supplierID(c)
	if !ok {
		return
	}
	submissionID, err := positiveID(c.Param("id"))
	if err != nil {
		response.Error(c, apperr.ErrInvalidParams)
		return
	}
	var body struct {
		Category   string   `json:"category"`
		Categories []string `json:"categories"`
		// GroupID 非空时只测该准入配置组下的行（按组做连通性测试）。
		GroupID int64 `json:"group_id"`
	}
	_ = c.ShouldBindJSON(&body)
	raw := body.Categories
	if len(raw) == 0 && strings.TrimSpace(body.Category) != "" {
		raw = []string{body.Category}
	}
	if len(raw) == 0 {
		// 2026-11：门户只做连通性检查，压测已退出。
		raw = []string{"CONNECTIVITY"}
	}
	type target struct{ label, platform string }
	targets := make([]target, 0, len(raw))
	for _, item := range raw {
		if strings.EqualFold(strings.TrimSpace(item), "STRESS") {
			response.Error(c, apperr.New(apperr.ErrNotFound.Code, "供应商门户不再提供压力测试", 404))
			return
		}
		label, platformCategory, valid := resolveTestCategory(item)
		if !valid {
			response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "类别只支持 CONNECTIVITY", 400))
			return
		}
		targets = append(targets, target{label: label, platform: platformCategory})
	}
	if h.svc.starter == nil {
		response.Error(c, apperr.New(apperr.ErrSystem.Code, "测试平台未接入", 503))
		return
	}
	ctx := c.Request.Context()
	header, err := h.svc.store.Get(ctx, supplierID, submissionID)
	if err != nil {
		writeSubmissionError(c, err)
		return
	}
	if header.Kind != submissionKindModelNew {
		rowConfigInvalid(c, "只有模型新增申报可以进行连通性检测")
		return
	}
	// 待补状态也允许继续测试；只有已接入/已通过的单子不再发起。
	switch header.Status {
	case submissionDraft, submissionPendingTest:
	default:
		response.Error(c, apperr.New(apperr.ErrIdempotency.Code, "当前状态不能发起测试", 409))
		return
	}
	rows, err := h.svc.store.Rows(ctx, []int64{submissionID})
	if err != nil {
		writeSubmissionError(c, err)
		return
	}
	if len(rows[submissionID]) == 0 {
		rowConfigInvalid(c, "请至少添加一条模型后再检测")
		return
	}
	// 压测是「门禁的一部分」：一个都没勾时连连通性都不该发起。
	// 原来这里静默放过（每一行都记 NOT_SELECTED 然后回 200），前端还按成功提示，
	// 结果供应商以为测过了、提交时却被门禁挡住（2026-10-28 用户报障）。
	wantStress := false
	for _, t := range targets {
		if t.platform == "stress" {
			wantStress = true
			break
		}
	}
	if wantStress && !anyStressSelected(rows[submissionID]) {
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "请至少勾选一个压力测试", 400))
		return
	}
	type item struct {
		RowID    string `json:"row_id"`
		Category string `json:"category"`
		Action   string `json:"action"`
		JobID    string `json:"job_id,omitempty"`
		Reason   string `json:"reason,omitempty"`
	}
	items := make([]item, 0, len(rows[submissionID])*len(targets))
	counts := map[string]int{}
	firstErr := error(nil)
	baseKey := strings.TrimSpace(c.GetHeader("Idempotency-Key"))
	for _, t := range targets {
		for _, row := range rows[submissionID] {
			if body.GroupID > 0 && (row.TestConfigGroupID == nil || *row.TestConfigGroupID != body.GroupID) {
				continue
			}
			// 幂等键带纳秒后缀：重测必须新建平台任务，不能被上次响应回放。
			key := baseKey + "-" + strconv.FormatInt(row.ID, 10) + "-" + t.platform + "-" + strconv.FormatInt(h.svc.now().UnixNano(), 10)
			jobID, action, err := h.startRowTest(ctx, supplierID, submissionID, row.ID, t.platform, key)
			entry := item{RowID: strconv.FormatInt(row.ID, 10), Category: t.label, Action: action, JobID: jobID}
			if err != nil {
				entry.Action = actionFailed
				entry.Reason = testFailureReason(err)
				if firstErr == nil {
					firstErr = err
				}
			}
			counts[entry.Action]++
			items = append(items, entry)
		}
	}
	result := gin.H{
		"categories": raw, "items": items,
		"started": counts[actionStarted], "skipped": counts[actionSkipped],
		"retried": counts[actionRetried], "not_selected": counts[actionNotSelected],
		"failed": counts[actionFailed],
	}
	if counts[actionFailed] > 0 && len(items) == counts[actionFailed] {
		// 全部失败时把原因带回，避免前端只看到 0。
		writeRowTestError(c, firstErr)
		return
	}
	response.Success(c, result)
}

// testFailureReason 给逐项明细用的简短原因（前端直接展示）。
func testFailureReason(err error) string {
	switch {
	case errors.Is(err, errCredentialMissing):
		return "未填写测试 Key"
	case errors.Is(err, tpdomain.ErrUnreachable):
		return "连不上测试平台，请确认已连接公司内网"
	case errors.Is(err, tpdomain.ErrNotConfigured):
		return "测试平台未接入"
	default:
		var apiErr *tpinfra.APIError
		if errors.As(err, &apiErr) {
			return apiErr.Error()
		}
		return "发起失败"
	}
}

// evaluateSubmitGate 按**原型口径**判断是否允许提交（000052 多配置组口径）。
//
// 规则的演进（写清楚，免得被"改回去"）：
//   - 000046 时代：主体只有一条凭据，规则是「所有模型都要有连通结果 + 至少一个压测」，
//     且**不看 verdict**（原型原话「结果不达标也属于有效结果」）。
//   - 000052：一行模型挂一个配置组，规则变成**按组**：
//     ① 本次申报**用到的每个组**，至少一个模型连通 verdict 通过；
//     ② 整批至少一个模型勾选了压力测试且有压测结果；
//     ③ 每一行都必须挂组。
//
// ① 是**变严**：以前"有结果"就行，现在通道里至少要有一个模型真连得上——
// 否则一组全挂的地址也能把申报推进审批，等于把问题丢给下游。
// 但「未通过的行」仍不拦（补测/待补由 supplement_required 处理），只要求每组有一个能通。
//
// ② 只校验"本次申报用到的组"：供应商建了 3 个组、这次只用了 1 个，
// 另外 2 个空组不能把他拦住（那不是他的漏测，是不相关的配置）。
//
// ③ 失效（换组/改地址/改模型）的旧结果不算数：按行所属组的**当前**凭据重算指纹比对。

// groupGateOrder 把本次申报用到的组按「卡片顺序」排好，用于文案里的「第 N 组」。
//
// 编号必须与前端卡片顺序一致（sort_order, id），否则用户照着提示去数卡片会数错。
func groupGateOrder(groups map[int64]supplypg.TestConfigGroupCredential) []supplypg.TestConfigGroupCredential {
	ordered := make([]supplypg.TestConfigGroupCredential, 0, len(groups))
	for _, group := range groups {
		ordered = append(ordered, group)
	}
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].SortOrder != ordered[j].SortOrder {
			return ordered[i].SortOrder < ordered[j].SortOrder
		}
		return ordered[i].ID < ordered[j].ID
	})
	return ordered
}

func modelListed(set map[string]struct{}, model string) bool {
	name := strings.ToLower(strings.TrimSpace(model))
	if name == "" {
		return true
	}
	if _, ok := set[name]; ok {
		return true
	}
	// 有的网关列表只给短名（glm-5.3-flash），申报里写的是 z-ai/glm-5.3-flash
	if idx := strings.LastIndex(name, "/"); idx >= 0 && idx+1 < len(name) {
		if _, ok := set[name[idx+1:]]; ok {
			return true
		}
	}
	return false
}

// describeGroupProblem 给结构性配置问题一个可读原因。
func describeGroupProblem(gid int64, groups map[int64]supplypg.TestConfigGroupCredential) string {
	group, ok := groups[gid]
	switch {
	case !ok:
		return "绑定的准入配置组不存在"
	case !group.Enabled:
		return "绑定的是已停用的配置组"
	case !validTestBaseURL(strings.TrimSpace(group.BaseURL)):
		return "配置组 Base URL 不是合法的 http/https 地址"
	case strings.TrimSpace(group.APIKey) == "":
		return "配置组缺少 API Key"
	}
	return "配置组不可用"
}

// probeRowConnectivity 返回空串表示通过，否则返回失败原因。
func probeRowConnectivity(ctx context.Context, row supplypg.SubmissionRowRecord, groups map[int64]supplypg.TestConfigGroupCredential) (string, string) {
	switch {
	case row.StandardModelID <= 0:
		return "FAIL", "未选择标准模型"
	case strings.TrimSpace(row.SupplierModelName) == "":
		return "FAIL", "缺少接口模型 ID"
	case row.TestConfigGroupID == nil || *row.TestConfigGroupID <= 0:
		return "FAIL", "未选择准入配置组"
	}
	group, ok := groups[*row.TestConfigGroupID]
	if !ok {
		return "FAIL", "绑定的准入配置组不存在"
	}
	if !group.Enabled {
		return "FAIL", "绑定的是已停用的配置组"
	}
	base := strings.TrimSpace(group.BaseURL)
	if !validTestBaseURL(base) {
		return "FAIL", "配置组 Base URL 不是合法的 http/https 地址"
	}
	key := strings.TrimSpace(group.APIKey)
	if key == "" {
		return "FAIL", "配置组缺少 API Key"
	}
	// 真打一次：/models 不计费、不需要模型参数。
	probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, strings.TrimRight(base, "/")+"/models", nil)
	if err != nil {
		return "FAIL", "地址无法解析"
	}
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return "FAIL", "连接失败（超时或域名不可达）"
	}
	defer func() { _ = resp.Body.Close() }()
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return "PASS", ""
	case resp.StatusCode == 401 || resp.StatusCode == 403:
		return "FAIL", fmt.Sprintf("鉴权失败（HTTP %d，Key 无效或无权限）", resp.StatusCode)
	case resp.StatusCode == 404:
		return "FAIL", "地址不是 OpenAI 兼容入口（/models 返回 404）"
	default:
		return "FAIL", fmt.Sprintf("上游不可用（HTTP %d）", resp.StatusCode)
	}
}

// checkSimulatedConnectivity 是上面那条规则的纯函数版本（不碰数据库，便于单测）。
func checkSimulatedConnectivity(list []supplypg.SubmissionRowRecord, groups map[int64]supplypg.TestConfigGroupCredential) error {
	if len(list) == 0 {
		return apperr.New(apperr.ErrInvalidParams.Code, "请至少填写一个模型后再提交", 400)
	}
	failures := make([]string, 0, len(list))
	for i, row := range list {
		reason := ""
		switch {
		case row.StandardModelID <= 0:
			reason = "未选择标准模型"
		case strings.TrimSpace(row.SupplierModelName) == "":
			reason = "缺少接口模型 ID"
		case row.TestConfigGroupID == nil || *row.TestConfigGroupID <= 0:
			reason = "未选择准入配置组"
		default:
			group, ok := groups[*row.TestConfigGroupID]
			switch {
			case !ok:
				reason = "绑定的准入配置组不存在"
			case !group.Enabled:
				reason = "绑定的是已停用的配置组"
			case !validTestBaseURL(group.BaseURL):
				reason = "配置组 Base URL 不是合法的 http/https 地址"
			case strings.TrimSpace(group.APIKey) == "":
				reason = "配置组缺少 API Key"
			}
		}
		if reason == "" {
			continue
		}
		name := row.StandardModelName
		if name == "" {
			name = row.SupplierModelName
		}
		if name == "" {
			name = fmt.Sprintf("第 %d 行", i+1)
		}
		failures = append(failures, name+"："+reason)
	}
	if len(failures) == 0 {
		return nil
	}
	shown := failures
	if len(shown) > 3 {
		shown = shown[:3]
	}
	message := "本地模拟连通检查未通过，本次未提交：" + strings.Join(shown, "；")
	if len(failures) > 3 {
		message += fmt.Sprintf("（共 %d 个模型失败）", len(failures))
	}
	return apperr.New(apperr.ErrInvalidParams.Code, message, 400)
}

// checkSubmissionCoverage 是门禁的纯规则部分（不碰数据库，便于单测）。
//
// 返回的 apperr 直接对前端展示，所以文案要带**组名与序号**——只说「还差几个模型」，
// 供应商在一屏多组的情况下根本不知道该去补哪一组。
func checkSubmissionCoverage(list []supplypg.SubmissionRowRecord, groups map[int64]supplypg.TestConfigGroupCredential) error {
	if len(list) == 0 {
		return errGateNoRows
	}

	// ③ 每一行都必须挂组：没挂组的行既不能测也不能判覆盖。
	for _, row := range list {
		if row.TestConfigGroupID == nil || *row.TestConfigGroupID <= 0 {
			return apperr.New(apperr.ErrInvalidParams.Code,
				"每个模型都必须选择准入配置组后再提交", 400)
		}
	}

	// ① 按组聚合：只统计本次申报里**有行挂载**的组。
	type groupCoverage struct {
		passed bool
		rows   int
	}
	coverage := make(map[int64]*groupCoverage, len(groups))
	for _, row := range list {
		groupID := *row.TestConfigGroupID
		bucket, ok := coverage[groupID]
		if !ok {
			bucket = &groupCoverage{}
			coverage[groupID] = bucket
		}
		bucket.rows++
		if bucket.passed {
			continue
		}
		if row.ConnectivityStale { // 换组/改地址后旧连通结果不算数
			continue
		}
		if row.ConnectivityStatus == nil || !isTerminalStatus(*row.ConnectivityStatus) {
			continue
		}
		if verdictOK(row.ConnectivityVerdict) {
			bucket.passed = true
		}
	}

	// 按**卡片顺序**逐个校验。
	//
	// 序号口径（2026-11-03 修正）：用下标 i+1，即「该组在全部组里是第几张卡片」，
	// 而不是"第几个用到的组"。原因：页面上卡片是按全部组编号展示的（第 1/2/3 组），
	// 若这里按"用到的组"重新计数，会出现「第 1 组「华南通道」」这种
	// **文案对、指向错**的提示——用户会去数第一张卡片（华东）。停用组、未被使用的组照样占号。
	for i, group := range groupGateOrder(groups) {
		if _, used := coverage[group.ID]; !used {
			continue // 未被本次申报使用的组不参与校验（但仍占用卡片序号）
		}
		if coverage[group.ID].passed {
			continue
		}
		note := ""
		if !group.Enabled {
			note = "（该组已停用，可改挂其它组）"
		}
		return apperr.New(apperr.ErrIdempotency.Code, fmt.Sprintf(
			"第 %d 组「%s」还没有连通成功的模型，请先在该组发起连通性测试%s", i+1, group.Name, note), 409)
	}

	// ② 整批至少一个压测模型，且勾选的行要有压测结果。
	selected, pendingStress := 0, 0
	for _, row := range list {
		if !row.ParticipateTest {
			continue
		}
		selected++
		if row.StressStatus == nil || row.StressStale || !isTerminalStatus(*row.StressStatus) {
			pendingStress++
		}
	}
	switch {
	case selected == 0:
		return apperr.New(apperr.ErrIdempotency.Code, "请至少勾选一个压力测试模型后再提交", 409)
	case pendingStress > 0:
		return apperr.New(apperr.ErrIdempotency.Code,
			fmt.Sprintf("勾选的模型里还有 %d 个没有压力测试结果，请先发起测试", pendingStress), 409)
	}
	return nil
}

// untestedRowCount 统计「还没有连通结果」的行数，提交放行时一并回给前端提示。
//
// 为什么放行还报：门禁只保证「每组有一个能通」，剩下的模型可能一个都没测；
// 审批侧需要知道这份申报的覆盖有多薄（原型页面底部也提示「共 N 个模型未测」）。
func untestedRowCount(list []supplypg.SubmissionRowRecord) int {
	count := 0
	for _, row := range list {
		if row.ConnectivityStatus == nil || row.ConnectivityStale || !isTerminalStatus(*row.ConnectivityStatus) {
			count++
		}
	}
	return count
}

var (
	errGateNoRows = errors.New("submission has no rows")
	// errTestConfigGroupMissing：该行还没选准入配置组（000052）。
	errTestConfigGroupMissing = apperr.New(apperr.ErrInvalidParams.Code,
		"该模型还没有选择准入配置组，请先在上方选择或新建配置组", 400)
	// 下面几个保留作语义锚点：日志、单测与后续「等待测试补齐」环节会用到，
	// 当前门禁直接返回带计数的 apperr，不再靠它们分支。
	errGateNoPassedRow         = errors.New("no row has a passed connectivity test")
	errGateConnectivityMissing = errors.New("some rows have no connectivity test")
	errGateStressMissing       = errors.New("no row has stress test")
	errGateReportStale         = errors.New("test report is stale after target change")
)

// anyStressSelected 报告这张单子里是否有任意一行勾选了压力测试。
func anyStressSelected(rows []supplypg.SubmissionRowRecord) bool {
	for _, row := range rows {
		if row.ParticipateTest {
			return true
		}
	}
	return false
}

// resolveTestCategory 把前端类别翻译成平台门类，并把映射收在一处。
func resolveTestCategory(raw string) (string, string, bool) {
	category := strings.ToUpper(strings.TrimSpace(raw))
	platformCategory, ok := submissionCategoryToPlatform[category]
	return category, platformCategory, ok && category != ""
}

// respondWithDTO 读出完整申报并回包（创建/保存草稿后前端需要 rows 才能继续渲染）。
func (h *supplierSubmissionHandler) respondWithDTO(c *gin.Context, supplierID, id int64) bool {
	ctx := c.Request.Context()
	header, err := h.svc.store.Get(ctx, supplierID, id)
	if err != nil {
		writeSubmissionError(c, err)
		return false
	}
	rows, err := h.svc.store.Rows(ctx, []int64{id})
	if err != nil {
		writeSubmissionError(c, err)
		return false
	}
	response.Success(c, buildSubmissionDTO(*header, rows[id]))
	return true
}

// applyConfigGroups 用**每行自己所挂配置组**的当前凭据重算「结果是否失效」并同步展示用地址。
//
// 为什么按行而不是按主体：000052 起一个主体有多组 URL/Key，用主体级一条会把
// 多组压回一组——A 组的模型会被 B 组的地址判失效（或反过来）。
// groups 为空时原样返回（退化成按行快照判定，历史数据不会被一片判红）。
func applyConfigGroups(rows []supplypg.SubmissionRowRecord, groups map[int64]supplypg.TestConfigGroupCredential) []supplypg.SubmissionRowRecord {
	if len(groups) == 0 {
		return rows
	}
	for i := range rows {
		if rows[i].TestConfigGroupID == nil {
			continue
		}
		group, ok := groups[*rows[i].TestConfigGroupID]
		if !ok {
			continue
		}
		rows[i].ApplyConfigGroup(&group)
	}
	return rows
}

// formatOptionalID 把可空 ID 转成 DTO 的字符串（nil → 空串，不 panic）。
//
// 行的 test_config_group_id 历史上可能为空（000052 之前的行未被回填覆盖到、
// 或组被物理删除），所以这里必须容忍 nil。
func formatOptionalID(value *int64) string {
	if value == nil {
		return ""
	}
	return strconv.FormatInt(*value, 10)
}

// deriveSubmissionResult 派生批次结果（2026-11 口径）：
//   - 未走到审批结论之前一律「进行中」，不提前给出通过/不通过；
//   - 审批完成后按行汇总：全通过=通过，部分通过=部分通过，全拒绝=不通过。
func deriveSubmissionResult(status string, rows []supplypg.SubmissionRowRecord) string {
	switch status {
	case submissionDraft, submissionPendingTest, submissionPending, submissionWithdrawn:
		return "IN_PROGRESS"
	}
	approved, rejected := 0, 0
	for _, row := range rows {
		switch row.RowStatus {
		case "ADMITTED":
			approved++
		case "REJECTED":
			rejected++
		}
	}
	switch {
	case approved > 0 && rejected == 0:
		return "APPROVED"
	case approved > 0 && rejected > 0:
		return "PARTIAL"
	case approved == 0 && rejected > 0:
		return "REJECTED"
	default:
		return "IN_PROGRESS"
	}
}

// formatOptionalTime 把可选时间格式化成 RFC3339（空指针返回空串）。
func formatOptionalTime(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// buildSubmissionDTO 组装前端契约；顺带推导测试状态与权限。
func buildSubmissionDTO(header supplypg.SubmissionHeader, rows []supplypg.SubmissionRowRecord) submissionDTO {
	submitted := header.Status == submissionPendingTest || header.Status == submissionPending || header.Status == submissionApproved
	dto := submissionDTO{
		ID: strconv.FormatInt(header.ID, 10), SubmissionNo: header.SubmissionNo,
		SubmitterName: header.SubmitterName, Region: header.Region,
		Kind: header.Kind, Status: header.Status,
		Revision: strconv.FormatInt(header.Revision, 10), Reason: header.Reason,
		Rows: make([]submissionRowDTO, 0, len(rows)), Permissions: permissionsFor(header.Kind, header.Status),
		CreatedAt: header.CreatedAt, UpdatedAt: header.UpdatedAt, SubmittedAt: header.SubmittedAt,
		ModelNames: make([]string, 0, len(rows)),
	}
	dto.RowCount = len(rows)
	dto.PublicRejectionReason = header.PublicRejectionReason
	dto.Result = deriveSubmissionResult(header.Status, rows)
	dto.UntestedModelCount = untestedRowCount(rows)
	for _, row := range rows {
		item := submissionRowDTO{
			Protocols: row.Protocols,
			ID:        strconv.FormatInt(row.ID, 10), InterfaceModelID: row.SupplierModelName,
			ClientRowID: row.ClientRowID, ResourceType: row.ResourceType, APIKeyConfigured: row.APIKeyConfigured,
			StandardModelID: strconv.FormatInt(row.StandardModelID, 10), StandardModelName: row.StandardModelName,
			OfficialID: row.OfficialID, Coefficient: row.Coefficient, TestBaseURL: row.TestBaseURL,
			ParticipateTest: row.ParticipateTest,
			ProbeStatus:     row.ProbeStatus,
			ProbeNote:       row.ProbeNote,
			Decision:        row.Decision,
			DecidedByName:   row.DecidedByName,
			DecidedAt:       formatOptionalTime(row.DecidedAt),
			// 000052：这三列仓储已经 SELECT+Scan 进来了，这里必须**搬进 DTO**。
			// 漏搬不会编译报错、不会类型报错，但会让前端「准入配置组」下拉全空、
			// rowsWithoutGroup 恒真 → 提交按钮永久禁用（QA 报的 P0 就是这个）。
			TestConfigGroupID:      formatOptionalID(row.TestConfigGroupID),
			TestConfigGroupName:    row.TestConfigGroupName,
			TestConfigGroupEnabled: row.TestConfigGroupEnabled,
		}
		dto.ModelNames = append(dto.ModelNames, row.StandardModelName)
		// 「失效」的正确判据：该任务的指纹 ≠ 该行**当前**凭据算出的指纹。
		// 不能拿 row.test_fingerprint 比——那一列连通/压测共用，跑一次压测就把它覆盖，
		// 连通性会被误判成"测试目标已变更"（2026-11-20 反馈）。
		connStale := row.ConnectivityFingerprint != "" && row.ConnectivityJobFingerprint != "" &&
			row.ConnectivityFingerprint != row.ConnectivityJobFingerprint
		stressStale := row.StressFingerprint != "" && row.StressJobFingerprint != "" &&
			row.StressFingerprint != row.StressJobFingerprint

		if row.ConnectivityStatus != nil {
			tested := isTerminalStatus(*row.ConnectivityStatus)
			passed := verdictOK(row.ConnectivityVerdict)
			item.ConnectivityJob = &submissionTestDTO{
				Category: "CONNECTIVITY", Status: *row.ConnectivityStatus, Tested: tested && !row.ConnectivityStale,
				Passed: passed, Verdict: deref(row.ConnectivityVerdict), Stale: connStale, ConnectionMS: row.ConnectionMS,
				ReportID: formatOptionalID(row.ConnectivityReportID), Failure: row.ConnectivityFailure,
			}
			item.ConnectivityTested, item.ConnectivityPassed = tested && !connStale, passed && !connStale
		}
		if row.StressStatus != nil {
			tested := isTerminalStatus(*row.StressStatus)
			passed := verdictOK(row.StressVerdict)
			item.StressJob = &submissionTestDTO{
				Category: "STRESS", Status: *row.StressStatus, Tested: tested && !row.StressStale,
				Passed: passed, Verdict: deref(row.StressVerdict), Stale: stressStale, RPS: row.RPS, TPS: row.TPS,
				ReportID: formatOptionalID(row.StressReportID), Failure: row.StressFailure,
			}
			item.StressTested, item.StressPassed = tested && !stressStale, passed && !stressStale
		}
		connVerdict := strings.ToLower(deref(row.ConnectivityVerdict))
		switch {
		case row.RowConnectivityStatus == rowStale:
			item.ConnectivityState = rowStale
		case row.ConnectivityStatus == nil:
			item.ConnectivityState = "NOT_TESTED"
		case *row.ConnectivityStatus == "QUEUED" || *row.ConnectivityStatus == "RUNNING":
			item.ConnectivityState = "TESTING"
		case connVerdict == "pass":
			item.ConnectivityState = "PASS"
		default:
			// 终态但不是 pass（fail / inconclusive / 空）：一律未通过。
			item.ConnectivityState = "FAIL"
		}
		item.ConnectivityStatus = strings.ToUpper(strings.TrimSpace(row.RowConnectivityStatus))
		item.ProbeNote = row.RowConnectivityNote
		if row.ResourceID > 0 {
			item.ResourceID = strconv.FormatInt(row.ResourceID, 10)
		}
		item.RowStatus = deriveRowStatus(row, submitted)
		item.SupplementRequired = submitted && item.RowStatus != rowPassed
		if item.SupplementRequired {
			dto.PendingRowCount++
		}
		dto.Rows = append(dto.Rows, item)
	}
	return dto
}

// 行状态（派生，不落库）：异步回调会改变测试结果，落库会过期。
const (
	rowUntested   = "UNTESTED"
	rowRunning    = "RUNNING"
	rowStale      = "STALE"
	rowPassed     = "PASSED"
	rowFailed     = "FAILED"
	rowSupplement = "SUPPLEMENT"
)

func deriveRowStatus(row supplypg.SubmissionRowRecord, submitted bool) string {
	switch {
	case row.ConnectivityStale || row.RowConnectivityStatus == rowStale:
		return rowStale
	case row.ConnectivityStatus == nil:
		if submitted {
			return rowSupplement
		}
		return rowUntested
	case !isTerminalStatus(*row.ConnectivityStatus):
		return rowRunning
	case verdictOK(row.ConnectivityVerdict):
		return rowPassed
	default:
		if submitted {
			return rowSupplement
		}
		return rowFailed
	}
}

// permissionsFor 是申报单是否可编辑/提交/撤回的唯一判定点。
func permissionsFor(kind, status string) submissionPermissionsDTO {
	if kind == submissionKindModelNew {
		switch status {
		case submissionDraft, submissionPendingTest:
			return submissionPermissionsDTO{CanEdit: true, CanSubmit: true}
		case submissionPending:
			return submissionPermissionsDTO{CanWithdraw: true}
		default:
			return submissionPermissionsDTO{}
		}
	}
	switch status {
	case submissionDraft:
		return submissionPermissionsDTO{CanEdit: true, CanSubmit: true, CanWithdraw: true}
	case submissionPending:
		return submissionPermissionsDTO{CanWithdraw: true}
	case submissionRejected, submissionWithdrawn:
		return submissionPermissionsDTO{CanEdit: true, CanSubmit: true}
	case submissionPendingTest:
		// 等待测试补齐：可以继续测、可以再提交、也可以撤回。
		return submissionPermissionsDTO{CanEdit: true, CanSubmit: true, CanWithdraw: true}
	default:
		return submissionPermissionsDTO{}
	}
}

func isTerminalStatus(status string) bool {
	switch status {
	case "SUCCEEDED", "FAILED", "ABORTED", "CANCELED":
		return true
	}
	return false
}

func verdictOK(verdict *string) bool {
	return verdict != nil && (*verdict == "pass" || *verdict == "pass_with_warnings")
}

func deref(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

// positiveID 解析正整数标识。
func positiveID(raw string) (int64, error) {
	id, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || id <= 0 {
		return 0, errors.New("invalid id")
	}
	return id, nil
}

func writeSubmissionResourceConflict(c *gin.Context, err error) bool {
	var conflict *supplypg.SubmissionResourceConflictsError
	if !errors.As(err, &conflict) {
		return false
	}
	response.ErrorData(c, apperr.New(apperr.ErrConflict.Code, conflict.Error(), 409), gin.H{"conflicting_rows": conflict.Conflicts})
	return true
}

// writeSubmissionError 把领域错误翻译成 HTTP 状态。
func writeSubmissionError(c *gin.Context, err error) {
	var appErr apperr.Error
	var inactiveModels *supplypg.InactiveSubmissionModelsError
	switch {
	case writeSubmissionResourceConflict(c, err):
		return
	case errors.As(err, &inactiveModels):
		response.ErrorData(c, apperr.New(apperr.ErrIdempotency.Code, inactiveModels.Error(), 409),
			gin.H{"inactive_standard_models": inactiveModels.Names})
	case errors.Is(err, supplypg.ErrInvalidSubmissionResourceType):
		rowConfigInvalid(c, "请选择每行的资源类型：官 Key、官转、号池或自部署。")
	case errors.Is(err, supplypg.ErrDuplicateSubmissionRows):
		rowConfigInvalid(c, "本次申报有重复行：同一标准模型的同一资源类型只能申报一行，请删除重复行或修改资源类型。")
	case errors.Is(err, supplypg.ErrInvalidSubmissionQuoteMultiplier):
		rowConfigInvalid(c, "供货报价倍率须大于 0 且不超过 1，最多三位小数。")
	case errors.Is(err, supply.ErrNotFound):
		response.Error(c, apperr.ErrNotFound)
	case errors.Is(err, supply.ErrRevisionConflict), errors.Is(err, supply.ErrInactive):
		response.Error(c, apperr.New(apperr.ErrIdempotency.Code, "申报单已变化，请刷新后重试", 409))
	case errors.Is(err, supply.ErrTestInProgress):
		// 这里原来是 default → 500「系统错误」：供应商在测试跑着的时候勾一下压力测试，
		// 保存直接报系统错误，勾选永远存不进去。改成能看懂、能行动的 409。
		// 注意文案：前端靠「申报单已变化」区分版本冲突与测试占用，别改成同一句。
		response.Error(c, apperr.New(apperr.ErrIdempotency.Code, "测试进行中，请等测试结果回来后再修改受测目标", 409))
	case errors.Is(err, supply.ErrForbidden):
		response.Error(c, apperr.ErrForbidden)
	case errors.As(err, &appErr):
		// 门禁这类「带计数的业务拒绝」直接透出原文案，别被兜底成系统错误。
		response.Error(c, appErr)
	default:
		response.Error(c, apperr.ErrSystem)
	}
}

// registerSupplierSubmissionRoutes 挂载供应商申报的正式接口。
func registerSupplierSubmissionRoutes(protected *gin.RouterGroup, deps Deps, idempotent gin.HandlerFunc) {
	handler := &supplierSubmissionHandler{svc: deps.SupplierSubmissions, protocolCatalog: deps.ProtocolCatalog}
	// 发起测试/重测是「每次点击都是一次新命令」：语义键必须带上客户端的幂等键，
	// 否则 body 固定不变（categories 就那两个值），第二次点击之后全被当成重复请求回放，
	// 页面上表现为「再点一次没反应」。见 middleware.ClientKeyBizKey。
	perClick := idempotent
	if deps.IdemStore != nil {
		perClick = middleware.Idempotency(deps.IdemStore, middleware.ClientKeyBizKey)
	}
	group := protected.Group("/submissions")
	group.GET("", handler.list)
	// 静态段先于参数段注册，避免 /model-options 被 /:id 吞掉。
	group.GET("/model-options", handler.modelOptions)
	// 导入相关是静态段，必须排在 /:id 之前，否则会被当成 id。
	group.GET("/filter-options", handler.filterOptions)
	group.GET("/import/template", handler.importTemplate)
	group.POST("/import/parse", handler.importParse)
	// Stable row IDs make these writes repeatable without a separate idempotency record.
	group.GET("/row-configs/:rowKey", handler.getRowConfig)
	group.GET("/row-configs/:rowKey/api-key", handler.getRowConfigAPIKey)
	group.PUT("/row-configs/:rowKey", handler.saveRowConfig)
	group.DELETE("/row-configs/:rowKey", handler.deleteRowConfig)
	group.GET("/:id", handler.detail)
	group.GET("/:id/rows/:rowId/test", handler.rowTest)
	group.DELETE("/:id/rows/:rowId", handler.deleteAttachedRowConfig)
	// 批量查进度：页面等结果时每几秒看一眼，只读。
	group.GET("/:id/test-progress", handler.testProgress)
	group.POST("/:id/rows/:rowId/test", perClick, handler.rowTest)
	// 写接口一律挂幂等（红线）。
	group.POST("", idempotent, handler.create)
	group.POST("/:id/restart", perClick, handler.restartModelSubmission)
	group.PUT("/:id", idempotent, handler.update)
	group.POST("/:id/tests", perClick, handler.batchTests)
	group.POST("/:id/submit", idempotent, handler.submit)
	reports := newSubmissionReportsHandler(handler, deps)
	// The required expected revision is consumed in the same transaction as the
	// attachments. It serializes retries without buffering multipart in JSON idempotency.
	group.POST("/:id/submit-with-reports", reports.submit)
	group.GET("/:id/performance-attachments", reports.read(true, false))
	group.GET("/:id/performance-attachments/:attachmentId", reports.read(true, false))
	group.GET("/:id/rows/:rowId/performance-attachments", reports.read(true, false))
	group.GET("/:id/rows/:rowId/performance-attachments/:attachmentId", reports.read(true, false))
	group.POST("/:id/withdraw", idempotent, handler.withdraw)
	// 压测报告原件（平台 performance-report.xlsx）。
	// 供应商没有平台凭据，只能由我们代理取回；归属校验按「报告 → 测试任务 → 申报行 → 供应商」。
	if deps.SupplyRoutes != nil && deps.SupplyRoutes.PerformanceReports != nil {
		group.GET("/:id/reports/:reportId/performance-report",
			(&supplierPerformanceReportHandler{reader: deps.SupplyRoutes.PerformanceReports, supplierID: handler.supplierID}).download)
	}
}

// protocolForCategory 只对压测给 openai；protocolprobe 必须留空。
func protocolForCategory(category string) string {
	if category == "stress" {
		return "openai"
	}
	return ""
}

// cloneStressParams 复制一份模板参数，避免调用方误改全局缓存。
func cloneStressParams() map[string]any {
	out := make(map[string]any, len(StressTemplateParams))
	for k, v := range StressTemplateParams {
		out[k] = v
	}
	return out
}
