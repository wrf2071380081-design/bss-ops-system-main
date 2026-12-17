package api

import (
	"strconv"

	"github.com/gin-gonic/gin"

	"model_bss/internal/api/middleware"
	"model_bss/pkg/apperr"
	"model_bss/pkg/response"
)

// AgentAssignmentRequirements 只读预检，正式审批仍由原审批接口执行。
//
// @Summary 供应商报价审批办理人要求
// @Tags Agent
// @Produce json
// @Security BearerAuth
// @Param id path int64 true "报价单 ID"
// @Success 200 {object} api.APIResponse "data 为报价版本及办理人要求"
// @Failure 400,401,403,404,409,500 {object} api.APIResponse
// @Router /api/internal/agent/quotes/{id}/assignment-requirements [get]
func (h *QuoteHandler) AgentAssignmentRequirements(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	op := middleware.OperatorFrom(c)
	if op == nil || op.PortalType != "INTERNAL" || op.OperatorType != "STAFF" || op.StaffID <= 0 {
		response.Error(c, apperr.ErrForbidden)
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.Error(c, apperr.ErrInvalidParams)
		return
	}
	res, err := h.approveSvc.AgentAssignmentRequirements(c.Request.Context(), id, ownerScopeOf(op))
	if err != nil {
		response.Error(c, approveErrToAppErr(err))
		return
	}
	response.Success(c, res)
}
