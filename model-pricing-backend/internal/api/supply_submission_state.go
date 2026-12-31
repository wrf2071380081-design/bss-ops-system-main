package api

// 供应商「申请下架 / 申请上架」的执行登记（内部办理人）。
//
// 链路（v0.2.3 恢复供应商侧发起）：
//
//	供应商提交 submission(kind=OFFLINE/ONLINE, 行=已接入资源)
//	  → 领导审批（复用 handling_approval：通过后建 CONFIG 节点，办理人=执行人）
//	  → 执行人在这里登记：为每条已批准的资源落一条 plan(同 kind) 并当场执行
//	    （复用 PlanWriter + PlanExecutor，与内部「计划」页的登记完成是同一条路径）
//	  → 申报行 COMPLETED，整单办完时流程/待办收口
//
// 为什么不另建一套「上下架申请单」：plan 的执行链（状态机、快照信封、通知、事件）
// 已经是权威实现，再造一份必然漂移；这里只补「申请 → 计划」这一段。
//
// 为什么不在这里自己改资源状态：资源状态的 change 必须走 plan 的规范信封校验，
// 直接 UPDATE 会让 resource_read 的一致性校验把整页打成 500（2026-11-08 踩过）。

import (
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"model_bss/internal/api/middleware"
	"model_bss/internal/domain/supply"
	"model_bss/internal/infra/supplypg"
	"model_bss/pkg/apperr"
	"model_bss/pkg/response"
)

type submissionStateChangeHandler struct {
	svc      *SupplierSubmissionService
	plans    SupplyPlanWriter
	executor SupplyPlanExecutor
}

type stateChangeBody struct {
	Reason string `json:"reason"`
	// CompletionNote 是「实际完成依据」（外部平台已操作），执行计划时要求必填。
	CompletionNote string `json:"completion_note"`
	// RowIDs 可选：只执行这些行（默认执行全部已批准且未完成的行）。
	RowIDs []string `json:"row_ids"`
}

// execute 登记上下架申请的实际完成（M3 域，内部员工 + 必须是本批办理人）。
//
// @Summary 登记供应商上下架申请的实际完成
// @Description 只有该申报当前的「测试与资源配置」办理人可以登记。逐条资源生成 plan(kind=OFFLINE/ONLINE) 并当场执行（与内部计划页同一条执行链），资源状态真正变化后申报行置 COMPLETED；整单全部办完时流程与待办一起收口。审批后资源版本已变化的行会得到 409（计划进入 BLOCKED），需要重新申请。
// @Tags 供应商申报
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param id path int64 true "submission.id"
// @Param Idempotency-Key header string true "幂等键"
// @Param body body stateChangeBody true "reason 必填；completion_note 必填"
// @Success 200 {object} api.APIResponse "code=0；data=Submission"
// @Failure 400,401,403,404,409,503 {object} api.APIResponse
// @Router /api/internal/submissions/{id}/state-change [post]
func (h *submissionStateChangeHandler) execute(c *gin.Context) {
	op := middleware.OperatorFrom(c)
	if op == nil || op.StaffID <= 0 {
		response.Error(c, apperr.ErrUnauthorized)
		return
	}
	if h == nil || h.svc == nil || h.plans == nil || h.executor == nil {
		response.Error(c, apperr.New(apperr.ErrSystem.Code, "供应模块未接入，暂不能登记", apperr.ErrSystem.Status))
		return
	}
	id, err := positiveID(c.Param("id"))
	if err != nil {
		response.Error(c, apperr.ErrInvalidParams)
		return
	}
	var body stateChangeBody
	if err := c.ShouldBindJSON(&body); err != nil {
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "JSON 解析失败：请提供 reason / completion_note", 400))
		return
	}
	reason := strings.TrimSpace(body.Reason)
	note := strings.TrimSpace(body.CompletionNote)
	if reason == "" || note == "" {
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "请填写办理说明与实际完成依据", 400))
		return
	}
	ctx := c.Request.Context()
	header, err := h.svc.store.GetByID(ctx, id)
	if err != nil {
		writeSubmissionError(c, err)
		return
	}
	if header.Kind != submissionKindOffline && header.Kind != submissionKindOnline {
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "该申报不是上下架申请", 400))
		return
	}
	if header.Status != "PROCESSING" {
		response.Error(c, apperr.New(apperr.ErrIdempotency.Code, "该申请还没通过审批或已经办结，不能登记", 409))
		return
	}
	tx, err := supplypg.GORMModelTxFromContext(ctx)
	if err != nil {
		writeSubmissionError(c, err)
		return
	}
	if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,0))", supplypg.SubmissionStateHandlingLockKey(id)); err != nil {
		writeSubmissionError(c, err)
		return
	}
	_, _, assigneeID, err := h.svc.store.FlowAssigneeForSubmission(ctx, id)
	if err != nil {
		writeSubmissionError(c, err)
		return
	}
	if assigneeID != op.StaffID {
		// 与「去办理」一致：只有当前办理人能登记，别人连是否存在都不提示。
		response.Error(c, apperr.ErrForbidden)
		return
	}
	expected, err := h.svc.store.ApprovalExpectedRevisions(ctx, id)
	if err != nil {
		writeSubmissionError(c, err)
		return
	}
	rows, err := h.svc.store.Rows(ctx, []int64{id})
	if err != nil {
		writeSubmissionError(c, err)
		return
	}
	wanted := map[int64]bool{}
	for _, raw := range body.RowIDs {
		if rowID, convErr := strconv.ParseInt(strings.TrimSpace(raw), 10, 64); convErr == nil && rowID > 0 {
			wanted[rowID] = true
		}
	}
	meta := supply.WriteMeta{
		ActorID:   strconv.FormatInt(op.StaffID, 10),
		Reason:    reason,
		RequestID: requestIDOf(c),
		// 审批已由领导通过、并把这个员工指定为本批办理人：等价于「模块维护授权」，
		// 不必再要求他本人是资源的归属采购人（资源归属可能早已换人）。
		CanMaintain: true,
	}
	now := time.Now().UTC()
	done := 0
	for _, row := range rows[id] {
		if row.RowStatus == "COMPLETED" || row.RowStatus == "CANCELED" || row.ResourceID <= 0 {
			continue
		}
		if len(wanted) > 0 && !wanted[row.ID] {
			continue
		}
		// 「审批通过」的判据是**审批信封里有没有这一行**：RecordNativeApproval 只把
		// decision <> REJECTED 的行写进信封，被驳回/未决策的行根本不在里面。
		// 不要用 Rows() 的 decision 字段——那条查询不取 decision，永远是空串
		// （2026-12-07 实测：用它做判据会让整个办理登记返回「没有可登记的资源」）。
		revision, approved := expected[row.ID]
		if !approved {
			continue
		}
		if revision == 0 {
			response.Error(c, apperr.New(apperr.ErrIdempotency.Code,
				"审批记录里缺少该资源的版本依据，请让审批人重新审批后再办理", 409))
			return
		}
		plan, err := h.plans.Create(ctx, meta, strconv.FormatInt(row.ResourceID, 10), revision, header.Kind, now)
		if err != nil {
			writeSupplyStateChangeError(c, err)
			return
		}
		result, err := h.executor.Execute(ctx, meta, plan.ID, plan.Revision, true, note)
		if err != nil {
			writeSupplyStateChangeError(c, err)
			return
		}
		if result == nil || result.Plan == nil || result.Plan.Status != "EXECUTED" {
			// BLOCKED 是「资源在审批后变了」的正常业务结果：计划留着，让人重新申请。
			response.Error(c, apperr.New(apperr.ErrIdempotency.Code,
				"资源状态在审批后已变化，本次登记未生效；请让供应商重新发起申请", 409))
			return
		}
		if _, err := h.svc.store.CompleteStateRow(ctx, id, row.ID, op.StaffID, requestIDOf(c), note); err != nil {
			writeSubmissionError(c, err)
			return
		}
		done++
	}
	if done == 0 {
		response.Error(c, apperr.New(apperr.ErrIdempotency.Code, "没有可登记的资源（已全部办完或都被驳回）", 409))
		return
	}
	// 回执只给「办了几条 + 单据最新状态」：页面按它刷新申报详情，不必再拉一次 DTO 全量。
	fresh, err := h.svc.store.GetByID(ctx, id)
	if err != nil {
		writeSubmissionError(c, err)
		return
	}
	receipt := gin.H{"id": strconv.FormatInt(id, 10), "status": fresh.Status, "kind": fresh.Kind, "handled": done}
	middleware.SetIdempotencyResult(c, receipt)
	response.Success(c, receipt)
}

// writeSupplyStateChangeError 把计划域的拒绝翻成可读的 HTTP 错误。
func writeSupplyStateChangeError(c *gin.Context, err error) {
	var appErr apperr.Error
	switch {
	case errors.As(err, &appErr):
		response.Error(c, appErr)
	case errors.Is(err, supply.ErrForbidden):
		response.Error(c, apperr.ErrForbidden)
	case errors.Is(err, supply.ErrNotFound):
		response.Error(c, apperr.ErrNotFound)
	case errors.Is(err, supply.ErrRevisionConflict):
		response.Error(c, apperr.New(apperr.ErrIdempotency.Code, "资源状态已变化，本次登记未生效", 409))
	case errors.Is(err, supply.ErrDependencyUnavailable):
		response.Error(c, apperr.New(apperr.ErrSystem.Code, "供应模块未接入，暂不能登记", apperr.ErrSystem.Status))
	default:
		response.Error(c, apperr.ErrSystem)
	}
}
