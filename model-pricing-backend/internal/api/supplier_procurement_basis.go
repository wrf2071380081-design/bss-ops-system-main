package api

// 供应商「采购计费明细」弹窗的读接口（第一期：系数 + 价格表）。
//
// 它是客户侧「销售计费明细」（customer_sale_basis.go）的对偶：同一个入口位置、同一套
// 表格结构，只是把「卖给客户的单价」换成「向供应商采购的单价」。
//
// 数据来源（写死在这里，避免后来人猜）：
//   - 系数：`resource.coefficient`（这条资源当前的采购系数，与列表「当前供货报价系数」列同源）；
//   - 价格表：
//       · 有商业基准（model_commercial_basis 的当前有效版本）→ 用基准行，单价 × 系数；
//       · 没有商业基准 → 用 standard_model.price_items（官方计费），单价 × 系数，
//         并在 basis_note 里明确写「官方计费 · 商业基准尚未确认」，不假装有依据；
//   - 阶梯价：官方计费/基准里同一 usage_key 的不同档位是不同的行（condition 不同），
//     这里逐行输出、不合并不去重 —— 合并会把两档价格抹成一条，是计价事故。
//
// 红线：只读，不改采购系数、不改计费口径；查不到就 available=false，不编数。

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"

	"model_bss/pkg/apperr"
	"model_bss/pkg/response"
)

// procurementBasisItem 是价格表的一行：一个计费项在本资源这次采购里的单价。
type procurementBasisItem struct {
	Label     string `json:"label"`
	UsageKey  string `json:"usage_key"`
	Measure   string `json:"measure"`
	Currency  string `json:"currency"`
	Condition string `json:"condition"`
	// UnitPrice 是「基准单价 × 采购系数」，8 位以内小数，去掉无意义的尾零。
	UnitPrice string `json:"unit_price"`
	// BasisPrice 是乘系数前的基准单价（给人核对用，不参与前端计算）。
	BasisPrice string `json:"basis_price"`
}

// procurementBasisDTO 是弹窗一次读全的载荷。
type procurementBasisDTO struct {
	Available       bool   `json:"available"`
	Reason          string `json:"reason,omitempty"`
	StandardModelID string `json:"standard_model_id"`
	ResourceID      string `json:"resource_id"`
	SupplierModelID string `json:"supplier_model_id"`
	ModelName       string `json:"model_name"`
	Region          string `json:"region"`
	Coefficient     string `json:"coefficient"`
	// BasisKind：COMMERCIAL（已确认的商业基准）/ OFFICIAL（官方计费兜底）。
	BasisKind string `json:"basis_kind"`
	// BasisLabel 是给人看的一句「计价依据是什么」，例如「商业基准 v2」「官方计费 · 商业基准尚未确认」。
	BasisLabel string                 `json:"basis_label"`
	BasisNote  string                 `json:"basis_note"`
	Currency   string                 `json:"currency"`
	Items      []procurementBasisItem `json:"items"`
}

// basisItemJSON 同时覆盖商业基准行与官方计费行的字段（两者字段名几乎一致）。
type basisItemJSON struct {
	ItemKey      string `json:"item_key"`
	UsageKey     string `json:"usage_key"`
	Label        string `json:"label"`
	DisplayName  string `json:"display_name"`
	Currency     string `json:"currency"`
	Amount       string `json:"amount"`
	UnitPrice    string `json:"unit_price"`
	UnitQuantity string `json:"unit_quantity"`
	UnitCode     string `json:"unit_code"`
	Condition    string `json:"condition"`
}

func (item basisItemJSON) key() string {
	if strings.TrimSpace(item.UsageKey) != "" {
		return strings.TrimSpace(item.UsageKey)
	}
	return strings.TrimSpace(item.ItemKey)
}

func (item basisItemJSON) price() string {
	if strings.TrimSpace(item.UnitPrice) != "" {
		return strings.TrimSpace(item.UnitPrice)
	}
	return strings.TrimSpace(item.Amount)
}

// SupplierProcurementBasis 读某条资源在**当前供应商**名下的采购计费依据。
//
// 隔离：资源必须属于登录主体（resource.supplier_id = 登录 supplier_id），
// 否则按「不存在」处理，不泄露别家资源的存在性。
func (rt *CommercialBasisRuntime) SupplierProcurementBasis(ctx context.Context, supplierID, resourceID int64) (*procurementBasisDTO, error) {
	dto := &procurementBasisDTO{
		ResourceID: strconv.FormatInt(resourceID, 10),
		Items:      []procurementBasisItem{},
	}
	var modelID int64
	var region, coefficient, supplierModelName string
	err := rt.raw.QueryRowContext(ctx, `
		SELECT standard_model_id, region, coefficient::text, COALESCE(supplier_model_name,'')
		  FROM resource WHERE id=$1 AND supplier_id=$2`, resourceID, supplierID).
		Scan(&modelID, &region, &coefficient, &supplierModelName)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errProcurementBasisNotFound
	}
	if err != nil {
		return nil, err
	}
	dto.StandardModelID = strconv.FormatInt(modelID, 10)
	dto.SupplierModelID = supplierModelName
	dto.Region = region
	dto.Coefficient = coefficient

	var modelName string
	if err := rt.raw.QueryRowContext(ctx, `SELECT COALESCE(name,'') FROM standard_model WHERE id=$1`, modelID).Scan(&modelName); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			dto.Reason = "标准模型已不存在，无法给出计费依据"
			return dto, nil
		}
		return nil, err
	}
	dto.ModelName = modelName

	rate, err := decimal.NewFromString(strings.TrimSpace(coefficient))
	if err != nil || rate.LessThanOrEqual(decimal.Zero) {
		dto.Reason = "该资源还没有有效的采购系数"
		return dto, nil
	}

	// 1) 优先当前有效的商业基准（内部确认过的计价依据）。
	var basisVersion int
	var basisItemsRaw string
	err = rt.raw.QueryRowContext(ctx, `
		SELECT version_no, items::text FROM model_commercial_basis
		 WHERE standard_model_id=$1 AND superseded_at IS NULL`, modelID).Scan(&basisVersion, &basisItemsRaw)
	switch {
	case err == nil:
		dto.BasisKind = "COMMERCIAL"
		dto.BasisLabel = "商业基准 v" + strconv.Itoa(basisVersion)
		dto.BasisNote = "计价依据：内部确认的商业基准；单价 = 基准单价 × 采购系数"
	case errors.Is(err, sql.ErrNoRows):
		// 2) 没有商业基准 → 官方计费兜底，并如实标注（不假装有依据）。
		dto.BasisKind = "OFFICIAL"
		dto.BasisLabel = "官方计费 · 商业基准尚未确认"
		dto.BasisNote = "计价依据：官方计费；商业基准尚未确认。单价 = 官方单价 × 采购系数"
		if raw := rt.loadOfficialItems(ctx, modelID); raw != "" {
			basisItemsRaw = raw
		}
	default:
		return nil, err
	}

	var rows []basisItemJSON
	if strings.TrimSpace(basisItemsRaw) != "" {
		if json.Unmarshal([]byte(basisItemsRaw), &rows) != nil {
			rows = nil
		}
	}
	if len(rows) == 0 {
		dto.Reason = "这个模型还没有可展示的计费依据（商业基准与官方计费都为空）"
		return dto, nil
	}

	for _, item := range rows {
		key := item.key()
		base := item.price()
		amount, perr := decimal.NewFromString(base)
		if perr != nil {
			// 价格不合法就跳过这一行：宁可少一行，也不显示一个错的单价。
			continue
		}
		unit := amount.Mul(rate).String()
		label := strings.TrimSpace(item.Label)
		if label == "" {
			label = strings.TrimSpace(item.DisplayName)
		}
		if label == "" {
			label = key
		}
		currency := strings.TrimSpace(item.Currency)
		if currency == "" {
			// 兜底：国内资源人民币、海外资源美元（与报价区域口径一致）。
			if region == "OVERSEAS" {
				currency = "USD"
			} else {
				currency = "CNY"
			}
		}
		dto.Items = append(dto.Items, procurementBasisItem{
			Label:      label,
			UsageKey:   key,
			Measure:    measureText(item.UnitQuantity, item.UnitCode),
			Currency:   currency,
			Condition:  strings.TrimSpace(item.Condition),
			UnitPrice:  unit,
			BasisPrice: base,
		})
		if dto.Currency == "" {
			dto.Currency = currency
		}
	}
	if len(dto.Items) == 0 {
		dto.Reason = "计费依据里没有可用的单价"
		return dto, nil
	}
	dto.Available = true
	return dto, nil
}

// loadOfficialItems 读标准模型的官方计费行（JSON 原文，交给同一套解析）。
func (rt *CommercialBasisRuntime) loadOfficialItems(ctx context.Context, modelID int64) string {
	var raw string
	if err := rt.raw.QueryRowContext(ctx, `SELECT COALESCE(price_items::text,'[]') FROM standard_model WHERE id=$1`, modelID).Scan(&raw); err != nil {
		return ""
	}
	if strings.TrimSpace(raw) == "[]" {
		return ""
	}
	return raw
}

var errProcurementBasisNotFound = errors.New("resource not found for this supplier")

// SupplierProcurementBasisHandler 是供应商门户的读接口。
//
//	@Summary	供应商 采购计费明细
//	@Tags		供应商门户
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id	path	int	true	"resource.id"
//	@Success	200	{object}	response.Body{data=procurementBasisDTO}
//	@Failure	400,401,404	{object}	response.Body
//	@Router		/api/supplier/models/{id}/procurement-basis [get]
func (rt *CommercialBasisRuntime) SupplierProcurementBasisHandler(c *gin.Context) {
	// 供应商门户的登录主体就是 supplier_id（与 /supplier/models 同一套取法）。
	supplierID, _, ok := supplierIDFromLogin(c)
	if !ok {
		return
	}
	resourceID, err := positiveID(c.Param("id"))
	if err != nil {
		response.Error(c, apperr.ErrInvalidParams)
		return
	}
	dto, err := rt.SupplierProcurementBasis(c.Request.Context(), supplierID, resourceID)
	if errors.Is(err, errProcurementBasisNotFound) {
		response.Error(c, apperr.ErrNotFound)
		return
	}
	if err != nil {
		response.Error(c, apperr.ErrSystem)
		return
	}
	response.Success(c, dto)
}
