// Package api 的 customer_onboarding.go：客户开通流程（G4-B2）。
//
// 三条路由（C 域，注册在 router_trade.go）：
//
//	POST /internal/customers/:id/onboarding   M8:E + 幂等  发起开通（首单先合同后配置）
//	GET  /internal/customers/:id/onboarding   M8:V         读流程进度（含 deeplink，前端直接用）
//	POST /internal/customers/:id/onboarding/models/:modelId/cancel M8:E + 幂等 取消单个未开通模型
//	POST /internal/customer-nodes/:id/complete M8:E + 幂等  完成节点（CONFIG 完成=写客户来源绑定）
//
// 与供应商流程的关系：表结构、唯一索引、审计写法共用；建流程/推进逻辑另写（路线 B），
// 供应商链路一行不动。
package api

import (
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"model_bss/internal/api/middleware"
	"model_bss/internal/domain/customer"
	"model_bss/pkg/apperr"
	"model_bss/pkg/response"
)

// CustomerOnboardingHandler 客户开通流程处理器。
type CustomerOnboardingHandler struct {
	svc *customer.OnboardingService
}

// NewCustomerOnboardingHandler 构造。
func NewCustomerOnboardingHandler(svc *customer.OnboardingService) *CustomerOnboardingHandler {
	return &CustomerOnboardingHandler{svc: svc}
}

// customerOnboardingErrToAppErr 领域错误 → HTTP 错误码。
//
// 409 的三种都要能指导操作：
//   - 已有进行中流程 → 先完成再发起
//   - 节点已完成 → 不能重复提交
//   - 前序未完成 → 先去办前一个节点
func customerOnboardingErrToAppErr(err error) apperr.Error {
	switch {
	case errors.Is(err, customer.ErrOnboardingInProgress),
		errors.Is(err, customer.ErrOnboardingNodeCompleted),
		errors.Is(err, customer.ErrOnboardingNodeNotReady),
		// 资料未齐属于「换个状态就能过」的业务冲突：先去档案与办理补齐资料。
		errors.Is(err, customer.ErrOnboardingContractDocs),
		// 已开通的模型不能取消（要走客户模型停用/下架）、已取消的不重复取消：
		// 都是「换个对象或换个时间就能过」的状态冲突。
		errors.Is(err, customer.ErrOnboardingModelNotCancelable),
		// 需求 08：明细已开通 / 已取消 / 已有生效来源，都是「换个对象或换个时间」才行的状态冲突。
		errors.Is(err, customer.ErrOnboardingModelAlreadyOpened),
		errors.Is(err, customer.ErrOnboardingModelCanceled),
		errors.Is(err, customer.ErrOnboardingModelActive),
		errors.Is(err, customer.ErrOnboardingConfigDone):
		return apperr.New(apperr.ErrConflict.Code, err.Error(), apperr.ErrConflict.Status) // 409
	case errors.Is(err, customer.ErrNotAssignee):
		// 权限问题不是参数问题：换个人/换个时间都不会过，用 403。
		return apperr.New(apperr.ErrForbidden.Code, err.Error(), apperr.ErrForbidden.Status)
	case errors.Is(err, customer.ErrOnboardingModelNotFound):
		return apperr.New(apperr.ErrNotFound.Code, err.Error(), apperr.ErrNotFound.Status) // 404
	case errors.Is(err, customer.ErrOnboardingFlowNotFound),
		errors.Is(err, customer.ErrOnboardingNodeNotFound),
		errors.Is(err, customer.ErrCustomerProfileNotFound),
		errors.Is(err, customer.ErrLinkResourceNotFound):
		return apperr.New(apperr.ErrNotFound.Code, err.Error(), apperr.ErrNotFound.Status) // 404
	case errors.Is(err, customer.ErrRepriceExecution), errors.Is(err, customer.ErrOnboardingModelsRequired),
		errors.Is(err, customer.ErrOnboardingQuoteRequired),
		errors.Is(err, customer.ErrOnboardingModelNotInQuote),
		errors.Is(err, customer.ErrOnboardingModelInvalid),
		errors.Is(err, customer.ErrOnboardingModelDuplicated),
		errors.Is(err, customer.ErrOnboardingResourceNotAdmitted),
		errors.Is(err, customer.ErrOnboardingRegionMismatch),
		// 客户没填注册地区 / 资源缺地区：都是「资料没补齐」，400 并给明确文案。
		errors.Is(err, customer.ErrCustomerRegionMissing),
		errors.Is(err, customer.ErrOnboardingResourceRegionMissing),
		errors.Is(err, customer.ErrOnboardingAssigneeRequired),
		errors.Is(err, customer.ErrOnboardingContractAssignee),
		errors.Is(err, customer.ErrOnboardingReasonRequired),
		errors.Is(err, customer.ErrOnboardingOperationInvalid),
		// 需求 08：取消必须勾「已确认生产平台停用或已清理」，没勾就是参数没给全。
		errors.Is(err, customer.ErrOnboardingProductionNotConfirmed),
		// 生产配置未登记 / 明细与资源不匹配 → 参数与环境不成立，400 让人去补配置。
		errors.Is(err, customer.ErrOnboardingModelNotReady),
		errors.Is(err, customer.ErrOnboardingModelMismatch),
		errors.Is(err, customer.ErrLinkModelMismatch),
		errors.Is(err, customer.ErrLinkResourceNotAdmitted):
		return apperr.New(apperr.ErrInvalidParams.Code, err.Error(), apperr.ErrInvalidParams.Status) // 400
	case errors.Is(err, customer.ErrLinkModelAlreadyActive),
		errors.Is(err, customer.ErrLinkDuplicateResource):
		// 写绑定时撞唯一索引：属于可解决的业务冲突（先归档旧绑定 / 该资源已绑定）。
		return apperr.New(apperr.ErrConflict.Code, err.Error(), apperr.ErrConflict.Status) // 409
	default:
		return apperr.ErrSystem
	}
}

// startOnboardingBody 发起开通请求体。
type startOnboardingBody struct {
	FirstOrder         bool                            `json:"first_order"`
	ContractAssigneeID int64                           `json:"contract_assignee_id"`
	ConfigAssigneeID   int64                           `json:"config_assignee_id"`
	Models             []customer.OnboardingModelInput `json:"models"`
	Reason             string                          `json:"reason"`
}

// addOnboardingModelsBody 追加待配置模型请求体。
//
// Operation 是可选的生产侧操作登记（实际操作时间/人员/完成依据），
// 对齐原型「先去生产平台配好、再回来登记」：填了就以它为审计依据，不填用系统口径。
type addOnboardingModelsBody struct {
	Models    []customer.OnboardingModelInput `json:"models"`
	Operation *customer.OperationRecord       `json:"operation"`
}

// AddOnboardingModels 给进行中的开通流程追加「模型 × 资源」（M8:E + 幂等）。
//
// @Summary 追加待配置模型（M8:E）
// @Description 原型里「配置资源」是逐模型的：审批通过后可以一个个模型挑来源。这里是增量入口——只要本次开通的 CONFIG 还没完成，就能继续往里加（重复加同一资源是幂等的）。
// @Tags 客户报价
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param id path int64 true "customer_profile.id"
// @Param Idempotency-Key header string true "幂等键"
// @Param body body addOnboardingModelsBody true "models[{standard_model_id,resource_id}]"
// @Success 200 {object} api.APIResponse "code=0；data=OnboardingFlow"
// @Failure 400 {object} api.APIResponse "code=10001 模型或资源参数非法"
// @Failure 403 {object} api.APIResponse "code=10003 无 M8:E"
// @Failure 404 {object} api.APIResponse "code=10004 客户/资源/流程不存在"
// @Failure 409 {object} api.APIResponse "code=10008 资源配置已完成，不能再追加"
// @Router /api/internal/customers/{id}/onboarding/models [post]
func (h *CustomerOnboardingHandler) AddOnboardingModels(c *gin.Context) {
	op := middleware.OperatorFrom(c)
	if op == nil {
		response.Error(c, apperr.ErrUnauthorized)
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "customer id 非法", apperr.ErrInvalidParams.Status))
		return
	}
	var body addOnboardingModelsBody
	if err := c.ShouldBindJSON(&body); err != nil {
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "JSON 解析失败：请提供 models[{standard_model_id,resource_id}]", apperr.ErrInvalidParams.Status))
		return
	}
	flow, err := h.svc.AddModels(c.Request.Context(), id, body.Models, body.Operation, op.OperatorID, requestIDOf(c))
	if err != nil {
		response.Error(c, customerOnboardingErrToAppErr(err))
		return
	}
	middleware.SetIdempotencyResult(c, flow)
	response.Success(c, flow)
}

// cancelOnboardingModelBody 取消办理请求体。
//
// 只有原因：取消的对象由路径上的 :modelId 决定，取消后能撤销的只有「重新申请」，
// 不需要额外的目标状态字段（多一个字段就多一种和库里对不上的可能）。
type cancelOnboardingModelBody struct {
	Reason string `json:"reason"`
}

// CancelOnboardingModel 取消本次开通里某个还没开通的模型（M8:E + 幂等）。
//
// @Summary 取消办理单个模型（M8:E）
// @Description 依据 15-ux §79「取消只针对未开通模型并留原因」：把本次开通里某个 PENDING 的模型置为 CANCELED 并留原因（落审计 CANCEL_MODEL）。已开通（OPENED）的模型不允许取消（409），已取消的也不重复取消。全部模型都取消时流程与 CONFIG 节点按取消收口（06-state §127「全取消不显示全成功」），否则流程会停在 PROCESSING 且同客户同报价无法再发起开通。
// @Tags 客户报价
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param id path int64 true "customer_profile.id"
// @Param modelId path int64 true "standard_model.id"
// @Param Idempotency-Key header string true "幂等键"
// @Param body body cancelOnboardingModelBody true "reason 必填"
// @Success 200 {object} api.APIResponse "code=0；data=OnboardingFlow"
// @Failure 400 {object} api.APIResponse "code=10001 缺少取消原因 / 模型 ID 非法"
// @Failure 401 {object} api.APIResponse "code=10002 未认证"
// @Failure 403 {object} api.APIResponse "code=10003 无 M8:E"
// @Failure 404 {object} api.APIResponse "code=10004 客户/流程/该模型不在本次开通里"
// @Failure 409 {object} api.APIResponse "code=10008 该模型已开通（不能取消）/ 流程已结束"
// @Router /api/internal/customers/{id}/onboarding/models/{modelId}/cancel [post]
func (h *CustomerOnboardingHandler) CancelOnboardingModel(c *gin.Context) {
	op := middleware.OperatorFrom(c)
	if op == nil {
		response.Error(c, apperr.ErrUnauthorized)
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "customer id 非法", apperr.ErrInvalidParams.Status))
		return
	}
	modelID, err := strconv.ParseInt(c.Param("modelId"), 10, 64)
	if err != nil || modelID <= 0 {
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "standard model id 非法", apperr.ErrInvalidParams.Status))
		return
	}
	var body cancelOnboardingModelBody
	if err := c.ShouldBindJSON(&body); err != nil {
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "JSON 解析失败：请提供 reason", apperr.ErrInvalidParams.Status))
		return
	}
	if strings.TrimSpace(body.Reason) == "" {
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "请填写取消原因", apperr.ErrInvalidParams.Status))
		return
	}
	flow, err := h.svc.CancelModel(c.Request.Context(), id, modelID, body.Reason, op.StaffID, requestIDOf(c))
	if err != nil {
		response.Error(c, customerOnboardingErrToAppErr(err))
		return
	}
	middleware.SetIdempotencyResult(c, flow)
	response.Success(c, flow)
}

// StartOnboarding 发起客户开通（M8:E + 幂等）。
//
// @Summary 发起客户开通流程（M8:E）
// @Description 首单顺序为 CONTRACT（合同与授信）→ CONFIG（资源配置）；非首单只有 CONFIG。一个客户同时只允许一条进行中流程（部分唯一索引兜底）。模型必须满足：资源存在、与所选标准模型一致、与客户同一部署节点、资源已准入。
// @Tags 客户报价
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param id path int64 true "customer_profile.id"
// @Param Idempotency-Key header string true "幂等键"
// @Param body body startOnboardingBody true "config_assignee_id / models 必填；first_order=true 时 contract_assignee_id 必填"
// @Success 200 {object} api.APIResponse "code=0；data=OnboardingFlow"
// @Failure 400 {object} api.APIResponse "code=10001 模型或办理人参数非法"
// @Failure 401 {object} api.APIResponse "code=10002 未认证"
// @Failure 403 {object} api.APIResponse "code=10003 无 M8:E"
// @Failure 404 {object} api.APIResponse "code=10004 客户或资源不存在"
// @Failure 409 {object} api.APIResponse "code=10008 该客户已有进行中的开通流程"
// @Router /api/internal/customers/{id}/onboarding [post]
func (h *CustomerOnboardingHandler) StartOnboarding(c *gin.Context) {
	op := middleware.OperatorFrom(c)
	if op == nil {
		response.Error(c, apperr.ErrUnauthorized)
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "customer id 非法", apperr.ErrInvalidParams.Status))
		return
	}
	var body startOnboardingBody
	if err := c.ShouldBindJSON(&body); err != nil {
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, fmt.Sprintf("JSON 解析失败：%s", err.Error()), apperr.ErrInvalidParams.Status))
		return
	}
	flow, err := h.svc.Start(c.Request.Context(), customer.StartOnboardingInput{
		CustomerProfileID:  id,
		FirstOrder:         body.FirstOrder,
		ContractAssigneeID: body.ContractAssigneeID,
		ConfigAssigneeID:   body.ConfigAssigneeID,
		Models:             body.Models,
		Reason:             body.Reason,
	}, op.StaffID, requestIDOf(c))
	if err != nil {
		response.Error(c, customerOnboardingErrToAppErr(err))
		return
	}
	middleware.SetIdempotencyResult(c, flow)
	response.Success(c, flow)
}

// GetOnboarding 客户开通进度（M8:V）。
//
// @Summary 客户开通流程进度（M8:V）
// @Description 返回最近一条流程的状态、当前节点、节点列表、本次模型与已写入的客户来源绑定，并附带 deeplink（/internal/customers/{id}?tab=onboarding）供前端直接跳转。
// @Tags 客户报价
// @Produce json
// @Security BearerAuth
// @Param id path int64 true "customer_profile.id"
// @Success 200 {object} api.APIResponse "code=0；data=OnboardingFlow"
// @Failure 400 {object} api.APIResponse "code=10001 客户 ID 非法"
// @Failure 401 {object} api.APIResponse "code=10002 未认证"
// @Failure 403 {object} api.APIResponse "code=10003 无 M8:V"
// @Failure 404 {object} api.APIResponse "code=10004 该客户还没有开通流程"
// @Param flow_id query int false "报价审批关联的开通批次"
// @Router /api/internal/customers/{id}/onboarding [get]
func (h *CustomerOnboardingHandler) GetOnboarding(c *gin.Context) {
	if middleware.OperatorFrom(c) == nil {
		response.Error(c, apperr.ErrUnauthorized)
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "customer id 非法", apperr.ErrInvalidParams.Status))
		return
	}
	var flowID int64
	if raw, ok := c.GetQuery("flow_id"); ok {
		flowID, err = strconv.ParseInt(raw, 10, 64)
		if err != nil || flowID <= 0 {
			response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "flow_id 非法", apperr.ErrInvalidParams.Status))
			return
		}
	}
	flow, err := h.svc.GetByFlow(c.Request.Context(), id, flowID)
	if err != nil {
		response.Error(c, customerOnboardingErrToAppErr(err))
		return
	}
	response.Success(c, flow)
}

// completeNodeBody 节点完成请求体。
//
// 这里**没有** expected_flow_revision，是刻意的：onboarding_flow 没有 revision 列，
// 没有东西可校验；并发保护由 CompleteContract / CompleteConfig 第一句的
// `SELECT ... FROM onboarding_flow WHERE id=$1 FOR UPDATE` 行锁保证
// （后到的请求读到节点已 COMPLETED，直接返回「该节点已完成」，审计也不会重复写）。
// 留一个"收但不校验"的字段比删掉更危险：前端会以为传了有用，后人可能据此去写
// "乐观锁失败重试"逻辑，纯属对着空气。
type completeNodeBody struct {
	Reason string `json:"reason"`
	// F12Reference：可选的外部凭据（合同号 / F12 记录号），原样写进审计。
	// 客户侧不走 F12 就绪校验，所以凭据由办理人手填以提高可追溯性。
	F12Reference string `json:"f12_reference"`
	// ModelIDs：本次确认开通的模型。空 = 整批开通；
	// 非空 = 只开通这些，其余按「取消办理」处理（15-ux §79）。
	ModelIDs []int64 `json:"model_ids"`
}

// CompleteCustomerNode 完成开通节点（M8:E + 幂等）。
//
// @Summary 完成客户开通节点（M8:E）
// @Description CONFIG 节点完成 = 按流程里的模型逐条写 customer_resource_link（全部成功才提交，任何冲突整批回滚；冲突返回 409 可读文案）；随后流程 COMPLETED。CONTRACT 节点完成由办理人填写说明确认「合同与授信已归档」（客户侧不走 F12 就绪快照），完成后把 CONFIG 推到 IN_PROGRESS。
// @Tags 客户报价
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param id path int64 true "onboarding_node.id"
// @Param Idempotency-Key header string true "幂等键"
// @Param body body completeNodeBody true "reason 必填；f12_reference 可选（合同号/F12 记录号，落审计）。无 expected_flow_revision：并发由 flow 行锁保证"
// @Success 200 {object} api.APIResponse "code=0；data=OnboardingFlow"
// @Failure 400 {object} api.APIResponse "code=10001 缺少说明"
// @Failure 401 {object} api.APIResponse "code=10002 未认证"
// @Failure 403 {object} api.APIResponse "code=10003 无 M8:E"
// @Failure 404 {object} api.APIResponse "code=10004 节点不存在"
// @Failure 409 {object} api.APIResponse "code=10008 节点已完成 / 前序未完成 / 绑定冲突"
// @Router /api/internal/customer-nodes/{id}/complete [post]
func (h *CustomerOnboardingHandler) CompleteCustomerNode(c *gin.Context) {
	op := middleware.OperatorFrom(c)
	if op == nil {
		response.Error(c, apperr.ErrUnauthorized)
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "node id 非法", apperr.ErrInvalidParams.Status))
		return
	}
	var body completeNodeBody
	if err := c.ShouldBindJSON(&body); err != nil {
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, fmt.Sprintf("JSON 解析失败：%s", err.Error()), apperr.ErrInvalidParams.Status))
		return
	}
	flow, err := h.svc.CompleteNode(c.Request.Context(), customer.CompleteNodeInput{
		NodeID:       id,
		Reason:       body.Reason,
		F12Reference: body.F12Reference,
		// 之前这里漏传：body 解析到了 model_ids，却没往下传，
		// 领域层永远收到空数组 → 按「整批开通」处理 → 取消勾选永远不生效。
		ModelIDs: body.ModelIDs,
		Operator: op.StaffID,
		Request:  requestIDOf(c),
	})
	if err != nil {
		response.Error(c, customerOnboardingErrToAppErr(err))
		return
	}
	middleware.SetIdempotencyResult(c, flow)
	response.Success(c, flow)
}

// EnsureOnboardingFlow 兜底补建客户开通流程（M8:E + 幂等）。
//
// @Summary 按审批派发的待办补建开通流程
// @Description 审批通过已经派了「客户模型开通 / 合同与授信」待办、但客户名下还没有进行中的流程时，按待办责任人把流程补出来（不写模型明细，来源由技术后续配置）。已有流程时幂等返回。
// @Tags 客户报价
// @Produce json
// @Security BearerAuth
// @Param id path int64 true "customer_profile.id"
// @Param Idempotency-Key header string true "幂等键"
// @Success 200 {object} api.APIResponse "code=0；data=OnboardingFlow"
// @Failure 400,401,403,404 {object} api.APIResponse
// @Router /api/internal/customers/{id}/onboarding/ensure [post]
func (h *CustomerOnboardingHandler) EnsureOnboardingFlow(c *gin.Context) {
	op := middleware.OperatorFrom(c)
	if op == nil {
		response.Error(c, apperr.ErrUnauthorized)
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "customer id 非法", apperr.ErrInvalidParams.Status))
		return
	}
	flow, err := h.svc.EnsureFlowFromTasks(c.Request.Context(), id, op.OperatorID, requestIDOf(c))
	if err != nil {
		response.Error(c, customerOnboardingErrToAppErr(err))
		return
	}
	middleware.SetIdempotencyResult(c, flow)
	response.Success(c, flow)
}

// ------------------------------------------------------------------
// 需求 08：单模型确认 / 按明细取消 / 批量确认
// ------------------------------------------------------------------

// confirmModelBody 单模型确认的请求体。
//
// 接受说明和销售改价执行记录。客户、标准模型、流程、资源全部由服务端按 onboarding_model_id 反查。
// 前端传了也不采信——否则可以造出"列表显示 A 资源、提交写了 B 资源"的错配。
type confirmModelBody struct {
	Execution *customer.RepriceExecution `json:"execution"`
	Note      string                     `json:"note"`
}

// ConfirmOnboardingModel 确认开通一个模型（需求 08，M8:E + 幂等）。
//
// @Summary 确认开通单个模型（M8:E）
// @Description 按开通明细 id 定位；校验办理人/流程/明细状态/资源自洽/区域一致后，
// @Description 同一事务写 link(ACTIVE) + 明细改 OPENED + 审计。不动流程节点状态。
// @Tags 客户报价
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param onboardingModelId path int64 true "customer_onboarding_model.id（不是标准模型 id）"
// @Param Idempotency-Key header string true "幂等键"
// @Success 200 {object} api.APIResponse "code=0；data={onboarding_model_id,link_id}"
// @Failure 403 {object} api.APIResponse "code=10003 不是该流程 CONFIG 节点办理人"
// @Failure 404 {object} api.APIResponse "code=10004 明细不存在"
// @Failure 409 {object} api.APIResponse "code=10005 已开通/已取消/已有生效来源/流程已结束"
// @Failure 400 {object} api.APIResponse "code=10001 生产配置未登记 / 资源与明细不匹配 / 区域冲突"
// @Router /api/internal/customer-onboarding/models/{onboardingModelId}/confirm [post]
func (h *CustomerOnboardingHandler) ConfirmOnboardingModel(c *gin.Context) {
	op := middleware.OperatorFrom(c)
	if op == nil {
		response.Error(c, apperr.ErrUnauthorized)
		return
	}
	id, err := strconv.ParseInt(c.Param("onboardingModelId"), 10, 64)
	if err != nil || id <= 0 {
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "onboarding_model_id 非法", apperr.ErrInvalidParams.Status))
		return
	}
	var body confirmModelBody
	if err := c.ShouldBindJSON(&body); err != nil && !errors.Is(err, io.EOF) {
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "请核对确认参数和实际执行时间", apperr.ErrInvalidParams.Status))
		return
	}
	result, err := h.svc.ConfirmModel(c.Request.Context(), id, body.Note, op.StaffID, requestIDOf(c), body.Execution)
	if err != nil {
		response.Error(c, customerOnboardingErrToAppErr(err))
		return
	}
	middleware.SetIdempotencyResult(c, result)
	response.Success(c, result)
}

// cancelModelBody 取消办理请求体。
//
// production_confirmed 是**硬门槛**：产品文档要求「已实际配置但尚未接入的资源，
// 取消办理前须确认生产平台相应停用或清理」，而 TOP 没有生产平台状态数据、系统校验不了，
// 所以只能由人明确勾选，不勾不许提交（不是提示语）。
type cancelModelBody struct {
	Reason              string `json:"reason"`
	ProductionConfirmed bool   `json:"production_confirmed"`
}

// CancelOnboardingModelByDetail 按明细取消办理（需求 08，M8:E + 幂等）。
//
// @Summary 取消办理单个模型（按明细，M8:E）
// @Description 必须勾选 production_confirmed=true（已确认生产平台停用或已清理）+ 原因必填。
// @Description 按明细 id 定位（按模型定位会在多资源场景误伤同行）。取消 ≠ 停用，不进入 DISABLED。
// @Tags 客户报价
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param onboardingModelId path int64 true "customer_onboarding_model.id"
// @Param Idempotency-Key header string true "幂等键"
// @Success 200 {object} api.APIResponse "code=0"
// @Failure 400 {object} api.APIResponse "code=10001 未勾选生产平台确认 / 原因必填"
// @Failure 409 {object} api.APIResponse "code=10005 已开通 / 流程已结束"
// @Router /api/internal/customer-onboarding/models/{onboardingModelId}/cancel [post]
func (h *CustomerOnboardingHandler) CancelOnboardingModelByDetail(c *gin.Context) {
	op := middleware.OperatorFrom(c)
	if op == nil {
		response.Error(c, apperr.ErrUnauthorized)
		return
	}
	id, err := strconv.ParseInt(c.Param("onboardingModelId"), 10, 64)
	if err != nil || id <= 0 {
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "onboarding_model_id 非法", apperr.ErrInvalidParams.Status))
		return
	}
	var body cancelModelBody
	_ = c.ShouldBindJSON(&body)
	if err := h.svc.CancelModelByDetail(c.Request.Context(), id, body.Reason, body.ProductionConfirmed, op.StaffID, requestIDOf(c)); err != nil {
		response.Error(c, customerOnboardingErrToAppErr(err))
		return
	}
	result := gin.H{"onboarding_model_id": strconv.FormatInt(id, 10)}
	middleware.SetIdempotencyResult(c, result)
	response.Success(c, result)
}

// batchConfirmBody 批量确认请求体（只传明细 id 列表）。
type batchConfirmBody struct {
	OnboardingModelIDs []int64 `json:"onboarding_model_ids"`
	Note               string  `json:"note"`
}

// BatchConfirmOnboardingModels 批量确认开通（需求 08，M8:E + 幂等）。
//
// @Summary 批量确认开通（M8:E）
// @Description 逐行调用**同一个**单模型确认实现；每行独立事务，部分成功允许，
// @Description 返回 succeeded[] / skipped[]（skipped 带可读原因）。重复 id 计入 skipped。
// @Description 不调用节点完成接口——节点仍由运营在流程页显式完成。
// @Tags 客户报价
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param Idempotency-Key header string true "幂等键"
// @Success 200 {object} api.APIResponse "code=0；data={succeeded:[],skipped:[]}"
// @Router /api/internal/customer-onboarding/batch-confirm [post]
func (h *CustomerOnboardingHandler) BatchConfirmOnboardingModels(c *gin.Context) {
	op := middleware.OperatorFrom(c)
	if op == nil {
		response.Error(c, apperr.ErrUnauthorized)
		return
	}
	var body batchConfirmBody
	if err := c.ShouldBindJSON(&body); err != nil {
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "请求体解析失败", apperr.ErrInvalidParams.Status))
		return
	}
	result, err := h.svc.BatchConfirm(c.Request.Context(), body.OnboardingModelIDs, body.Note, op.StaffID, requestIDOf(c))
	if err != nil {
		response.Error(c, customerOnboardingErrToAppErr(err))
		return
	}
	middleware.SetIdempotencyResult(c, result)
	response.Success(c, result)
}
