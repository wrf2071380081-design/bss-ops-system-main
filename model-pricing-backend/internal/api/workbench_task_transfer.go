package api

import (
	"errors"
	"strconv"

	"github.com/gin-gonic/gin"

	"model_bss/internal/api/middleware"
	"model_bss/internal/domain/workbench"
	"model_bss/pkg/apperr"
	"model_bss/pkg/response"
)

type taskTransferBody struct {
	AssigneeID  int64  `json:"assignee_id" form:"assignee_id" binding:"required,gt=0"`
	RecipientID int64  `json:"recipient_id" form:"recipient_id" binding:"required,gt=0"`
	Version     string `json:"version"`
}

func (h *WorkbenchInboxHandler) PreviewTaskTransfer(c *gin.Context) {
	var body taskTransferBody
	if err := c.ShouldBindQuery(&body); err != nil {
		response.Error(c, apperr.ErrInvalidParams)
		return
	}
	h.transferTask(c, body)
}

func (h *WorkbenchInboxHandler) ConfirmTaskTransfer(c *gin.Context) {
	var body taskTransferBody
	if err := c.ShouldBindJSON(&body); err != nil || len(body.Version) != 64 {
		response.Error(c, apperr.ErrInvalidParams)
		return
	}
	h.transferTask(c, body)
}

func (h *WorkbenchInboxHandler) transferTask(c *gin.Context, body taskTransferBody) {
	op := middleware.OperatorFrom(c)
	if op == nil || op.StaffID <= 0 {
		response.Error(c, apperr.ErrUnauthorized)
		return
	}
	nodeID, err := strconv.ParseInt(c.Param("nodeId"), 10, 64)
	if err != nil || nodeID <= 0 {
		response.Error(c, apperr.ErrInvalidParams)
		return
	}
	result, err := h.svc.TransferTask(c.Request.Context(), workbench.TaskTransferRequest{
		NodeID: nodeID, ActorID: op.StaffID, AssigneeID: body.AssigneeID,
		RecipientID: body.RecipientID, Version: body.Version, RequestID: requestIDOf(c),
	})
	switch {
	case errors.Is(err, workbench.ErrTransferForbidden):
		response.Error(c, apperr.ErrForbidden)
	case errors.Is(err, workbench.ErrTransferRecipient):
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "请选择另一名在用的普通内部员工", 400))
	case errors.Is(err, workbench.ErrTransferUnavailable):
		response.Error(c, apperr.New(apperr.ErrIdempotency.Code, "该任务已没有可交接的办理范围，请刷新待办", 409))
	case errors.Is(err, workbench.ErrTransferChanged):
		response.Error(c, apperr.New(apperr.ErrIdempotency.Code, "办理人或待办范围已变化，请刷新后重新核对", 409))
	case err != nil:
		response.Error(c, apperr.ErrSystem)
	default:
		if body.Version != "" {
			middleware.SetIdempotencyResult(c, result)
		}
		response.Success(c, result)
	}
}
