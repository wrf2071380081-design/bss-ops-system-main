package api

import (
	"github.com/gin-gonic/gin"
	"model_bss/internal/api/middleware"
	"model_bss/internal/domain/supply"
	"model_bss/pkg/response"
)

func refreshResourceEvidenceHandler(writer SupplyResourceEvidenceWriter) gin.HandlerFunc {
	return func(c *gin.Context) {
		if writer == nil {
			supplyHTTPError(c, supply.ErrDependencyUnavailable)
			return
		}
		if _, err := planPositiveID(c.Param("id")); err != nil {
			supplyHTTPError(c, err)
			return
		}
		var req struct {
			Revision string `json:"expected_revision"`
			Reason   string `json:"reason"`
		}
		if err := decodeSupplyRequest(c, &req, []string{"expected_revision", "reason"}); err != nil {
			supplyHTTPError(c, err)
			return
		}
		expected, err := planPositiveID(req.Revision)
		if err != nil {
			supplyHTTPError(c, err)
			return
		}
		meta, err := supplyWriteMeta(c, req.Reason)
		if err != nil {
			supplyHTTPError(c, err)
			return
		}
		// 任务 21 §2.3：完成技术办理之后再补测是真实顺序（admit 会置 CONFIG=COMPLETED）。
		// 这里把「调用方是否另有维护授权（M1:E）」交给领域层，由它决定能否补挂一次证据；
		// 权限字符串不进领域层，领域层只接收结论。
		meta.CanMaintain = supplyCanMaintain(c)
		r, err := writer.RefreshEvidence(c.Request.Context(), meta, c.Param("id"), expected)
		if err != nil {
			supplyHTTPError(c, err)
			return
		}
		if r == nil || r.ID != c.Param("id") {
			supplyHTTPError(c, supply.ErrReadContract)
			return
		}
		receipt := gin.H{"resource_id": r.ID, "revision": uintString(r.Revision), "report_id": r.LatestReportID, "state": r.State}
		middleware.SetIdempotencyResult(c, receipt)
		response.Success(c, receipt)
	}
}
