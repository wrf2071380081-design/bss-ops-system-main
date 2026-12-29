// Package api 的 customer_resource_quote.go：客户报价资源口径的 HTTP 层。
//
// 三个接口：
//   - GET  /internal/quote-candidates      报价候选资源（供应域判可报价的那些）
//   - POST /internal/customer-quotes/resource 按供应资源出单（quote_type=RESOURCE）
//   - GET  /internal/resources/:id/affected-customers 这条资源影响哪些客户
//
// 权限口径：
//   - 候选与出单：M9（客户报价）——候选是报价的输入，出单是报价动作。
//   - 受影响客户：M8（客户管理）——返回的是客户身份信息，比报价本身更敏感。
package api

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"model_bss/internal/infra/db"

	"model_bss/internal/api/middleware"
	"model_bss/internal/domain/customer"
	"model_bss/pkg/apperr"
	"model_bss/pkg/response"
)

// resourceQuoteItemBody 是一条资源口径明细。
type resourceQuoteItemBody struct {
	ResourceID   int64  `json:"resource_id" binding:"required"`
	PriceItemKey string `json:"price_item_key" binding:"required"`
	UnitPrice    string `json:"unit_price"`
	// Coefficient 对外报价系数（编辑器里销售填的原值）。必填——
	// 系数是报价单主数据，导出直接用它，事后从单价倒推会因官方价变动而失真。
	Coefficient string `json:"coefficient" binding:"required"`
	// PricingMode 计价方式（需求 06）：COEFFICIENT（默认）/ AMOUNT。
	// AMOUNT 时服务端会按 amount_input 重算系数与单价，并与这两个字段比对。
	PricingMode string `json:"pricing_mode,omitempty"`
	// AmountInput 金额模式下用户填的销售金额原值（decimal 字符串）。
	AmountInput string `json:"amount_input,omitempty"`
}

// resourceQuoteBody 是资源口径报价请求体。
type resourceQuoteBody struct {
	CommercialTerms string     `json:"commercial_terms" binding:"max=200"`
	Platform        string     `json:"platform,omitempty" binding:"omitempty,oneof=CN OVERSEAS"`
	CustomerID      int64      `json:"customer_id"`
	CustomerName    string     `json:"customer_name" binding:"max=128"`
	Formal          bool       `json:"formal"`
	ValidTo         *time.Time `json:"valid_to,omitempty"`
	// OurCompany 我方签约主体：报价信息里手填，随单存下来（老单可为空）。
	ExportSource bool                    `json:"export_source,omitempty"`
	OurCompany   string                  `json:"our_company,omitempty"`
	Items        []resourceQuoteItemBody `json:"items" binding:"required"`
}

// ListResourceQuoteCandidates 报价候选资源（可报价的资源）。
//
// @Summary 客户报价候选资源（已接入且可报价）
// @Tags 客户报价
// @Security BearerAuth
// @Param keyword query string false "模型名/官方 ID/供应商名/供应模型 ID 模糊匹配"
// @Param page query int false "页码"
// @Param size query int false "每页条数，1至200"
// @Success 200 {object} response.Body "code=0；data={list,total,page,size}"
// @Failure 401,403,503 {object} response.Body
// @Router /api/internal/quote-candidates [get]
func (h *CustomerHandler) ListResourceQuoteCandidates(c *gin.Context) {
	op := middleware.OperatorFrom(c)
	if op == nil {
		response.Error(c, apperr.ErrUnauthorized)
		return
	}
	keyword := strings.TrimSpace(c.Query("keyword"))
	// region 由调用方按客户所在区域传入（CN / OVERSEAS）；不传则不限制。
	region := strings.TrimSpace(c.Query("region"))
	page, size := parsePageQuery(c)
	var result *customer.ResourceQuoteCandidatePage
	var err error
	if raw := c.Param("id"); raw != "" {
		id, parseErr := strconv.ParseInt(raw, 10, 64)
		if parseErr != nil || id <= 0 {
			response.Error(c, apperr.ErrInvalidParams)
			return
		}
		result, err = h.svc.CustomerQuoteCandidates(c.Request.Context(), id, scopeOf(op), keyword, page, size)
	} else {
		result, err = h.svc.ListResourceQuoteCandidates(c.Request.Context(), keyword, region, page, size)
	}
	if err != nil {
		response.Error(c, customerErrToAppErr(err))
		return
	}
	response.Success(c, result)
}

// GenerateResourceQuote 按供应资源生成客户报价（M9:E + 幂等）。
//
// @Summary 按供应资源生成客户报价
// @Description items 每条是 (resource_id, price_item_key, unit_price)。服务端按「官方价项 × 采购系数」算采购成本，floor = 成本 /(1-最低毛利)，任一 unit_price < floor → 409（须走特价审批）。落库 status=DRAFT，version_no=MAX+1。
// @Tags 客户报价
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param Idempotency-Key header string true "幂等键"
// @Param body body resourceQuoteBody true "customer_id / items 必填"
// @Success 200 {object} response.Body "code=0；data=报价单"
// @Failure 400 {object} response.Body "code=10001 参数非法 / 资源不可报价 / 没有该价项"
// @Failure 401,403 {object} response.Body
// @Failure 409 {object} response.Body "code=10005 低于 floor（含 floor_violations[]）"
// @Router /api/internal/customer-quotes/resource [post]
func (h *CustomerHandler) GenerateResourceQuote(c *gin.Context) {
	h.resourceQuote(c, false, false)
}

func (h *CustomerHandler) FirstCustomerQuote(c *gin.Context) {
	h.resourceQuote(c, false, true)
}

func (h *CustomerHandler) PreviewResourceQuote(c *gin.Context) {
	h.resourceQuote(c, true, false)
}

func (h *CustomerHandler) resourceQuote(c *gin.Context, preview, first bool) {
	op := middleware.OperatorFrom(c)
	if op == nil {
		response.Error(c, apperr.ErrUnauthorized)
		return
	}
	var body resourceQuoteBody
	if err := c.ShouldBindJSON(&body); err != nil {
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, fmt.Sprintf("JSON 解析失败：%s", err.Error()), apperr.ErrInvalidParams.Status))
		return
	}
	if first && (body.CustomerID != 0 || !body.Formal || strings.TrimSpace(body.CustomerName) == "") || !first && body.CustomerID <= 0 {
		response.Error(c, apperr.ErrInvalidParams)
		return
	}
	items := make([]customer.ResourceQuoteItemInput, 0, len(body.Items))
	for _, it := range body.Items {
		items = append(items, customer.ResourceQuoteItemInput{
			ResourceID: it.ResourceID, PriceItemKey: it.PriceItemKey,
			UnitPrice: it.UnitPrice, Coefficient: it.Coefficient,
			PricingMode: it.PricingMode, AmountInput: it.AmountInput,
		})
	}
	input := customer.GenerateResourceQuoteInput{
		CommercialTerms: body.CommercialTerms, Platform: body.Platform,
		CustomerID: body.CustomerID, ValidTo: body.ValidTo, OurCompany: body.OurCompany, ExportSource: body.ExportSource, Items: items,
	}
	if preview {
		lines, err := h.svc.PreviewResourceQuote(c.Request.Context(), input, scopeOf(op))
		if err != nil {
			response.Error(c, customerErrToAppErr(err))
			return
		}
		response.Success(c, gin.H{"customer_id": body.CustomerID, "items": lines})
		return
	}
	if body.Formal {
		outer := db.FromContext(c.Request.Context())
		if outer == nil || h.exporter == nil || (first && h.registry == nil) {
			response.Error(c, apperr.ErrInvalidParams)
			return
		}
		var result gin.H
		stage := "customer"
		// 幂等中间件也会记录失败结果。保存点确保建档、草稿、正式单一起撤销。
		err := outer.Transaction(func(tx *gorm.DB) error {
			ctx := db.WithDB(c.Request.Context(), tx)
			if first {
				profile, err := h.registry.Create(ctx, customer.CreateCustomerInput{LegalName: strings.TrimSpace(body.CustomerName), OwnerSalesOperatorID: op.StaffID, Reason: "首次正式报价建档"}, op.StaffID, requestIDOf(c))
				if err != nil {
					return err
				}
				input.CustomerID = profile.ID
			}
			stage = "quote"
			input.ExportSource = true
			draft, err := h.svc.GenerateResourceQuote(ctx, input, scopeOf(op), op.OperatorID, requestIDOf(c))
			if err != nil {
				return err
			}
			stage = "export"
			exported, err := h.exporter.ExportNewQuote(ctx, scopeOf(op), draft.ID, "xlsx", "", op.OperatorID, requestIDOf(c))
			if err != nil {
				return err
			}
			result = gin.H{"owner_sales_operator_id": draft.OwnerSalesID, "created_at": exported.ExportedAt, "version_no": 1, "price_book_version": draft.PriceBookVersion, "id": exported.QuoteID, "quote_no": exported.QuoteNo, "customer_id": input.CustomerID, "status": customer.QuoteStatusFormal, "quote_type": "RESOURCE", "item_count": draft.ItemCount, "below_floor_count": draft.BelowFloorCount}
			return nil
		})
		if err != nil {
			switch stage {
			case "customer":
				if !writeSubjectDedupError(c, err) {
					response.Error(c, customerRegistryErrToAppErr(err))
				}
			case "export":
				response.Error(c, specialErrToAppErr(err))
			default:
				response.Error(c, customerErrToAppErr(err))
			}
			return
		}
		middleware.SetIdempotencyResult(c, result)
		response.Success(c, result)
		return
	}
	res, err := h.svc.GenerateResourceQuote(c.Request.Context(), input, scopeOf(op), op.OperatorID, requestIDOf(c))
	if err != nil {
		var floorErr *customer.ResourceQuoteFloorError
		if errors.As(err, &floorErr) {
			response.ErrorData(c, apperr.New(apperr.ErrIdempotency.Code,
				fmt.Sprintf("%s（违规 %d 项）", customer.ErrBelowFloor.Error(), len(floorErr.Violations)),
				apperr.ErrIdempotency.Status), map[string]interface{}{
				"floor_violations": floorErr.Violations,
			})
			return
		}
		response.Error(c, customerErrToAppErr(err))
		return
	}
	middleware.SetIdempotencyResult(c, res)
	response.Success(c, res)
}

// ListResourceAffectedCustomers 查这条供应资源影响哪些客户。
//
// @Summary 供应资源影响的客户
// @Tags 客户报价
// @Security BearerAuth
// @Param id path string true "资源 bigint 字符串 ID"
// @Success 200 {object} response.Body "code=0；data={resource_id,list,total}"
// @Failure 400,401,403,503 {object} response.Body
// @Router /api/internal/resources/{id}/affected-customers [get]
func (h *CustomerHandler) ListResourceAffectedCustomers(c *gin.Context) {
	op := middleware.OperatorFrom(c)
	if op == nil {
		response.Error(c, apperr.ErrUnauthorized)
		return
	}
	resourceID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || resourceID <= 0 {
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "资源 ID 必须是正整数", apperr.ErrInvalidParams.Status))
		return
	}
	result, err := h.svc.ListCustomersAffectedByResource(c.Request.Context(), scopeOf(op), resourceID)
	if err != nil {
		response.Error(c, customerErrToAppErr(err))
		return
	}
	response.Success(c, result)
}

// GetQuoteForEdit 读一张报价单用于「继续编辑」回填（M9:V）。
//
// @Summary 读取报价单用于继续编辑
// @Description 返回报价单头（客户/版本/状态/我方主体）+ 按供应来源分组的明细（官方价项 + 已存单价与地板价）。SKU 口径的老明细无法在资源口径编辑器里表达，计入 skipped_items。
// @Tags 客户报价
// @Produce json
// @Security BearerAuth
// @Param id path int64 true "customer_quote.id"
// @Success 200 {object} response.Body "code=0；data={id,customer_id,customer_name,version_no,status,our_company,valid_until,lines[],skipped_items}"
// @Failure 400,401,403,404 {object} response.Body
// @Router /api/internal/customer-quotes/{id} [get]
func (h *CustomerHandler) GetQuoteForEdit(c *gin.Context) {
	op := middleware.OperatorFrom(c)
	if op == nil {
		response.Error(c, apperr.ErrUnauthorized)
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "id 非法", apperr.ErrInvalidParams.Status))
		return
	}
	quote, err := h.svc.GetQuoteForEdit(c.Request.Context(), id, scopeOf(op))
	if err != nil {
		response.Error(c, customerErrToAppErr(err))
		return
	}
	response.Success(c, quote)
}
