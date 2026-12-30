package api

// 客户「销售计费明细」弹窗的读接口（第一期：倍率 + 价格表）。
//
// 原型（Token-Ops v0.2.3）在客户接入模型列表的「客户销售系数」列上挂一个小按钮，
// 点开是 d2OpenCustomerPrice：当前销售倍率 + 计价基准摘要 + 价格表。
// 弹出的是**冻结点**（报价当时定下来的卖价），不是实时重算——它回答「当时按什么定的」。
//
// 第一期的范围（产品明确）：
//   - 只给「倍率 + 价格表」；
//   - 「计价基准」用**官方计费**占位，并明确标注「商业基准尚未确认」——
//     商业基准（内部确认的采购依据，带版本/确认人/差异）还没实现，不能硬造。
//
// 数据来源（写死在这里，避免后来人猜）：
//   - 倍率：customer_quote_item.quotation_coefficient —— 该客户该模型当前绑定引用的正式报价明细，
//     与「客户报价系数」列（customer_resource_link_store 的 quote_coefficient 子查询）同源同序；
//   - 逐项价格：优先取同一张报价单里的冻结单价 customer_quote_item.unit_price；
//     该单没有对应明细时退回 standard_model.price_items 的官方价，并在 price_source 里标注；
//   - 依据来源 / 核验日期：standard_model.sources / standard_model.checked_at。

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"model_bss/internal/api/middleware"
	"model_bss/pkg/apperr"
	"model_bss/pkg/response"
)

// saleBasisSource 是官方来源链接。
type saleBasisSource struct {
	Label string `json:"label"`
	URL   string `json:"url"`
}

// saleBasisItem 是价格表的一行：一个计费项在**这次报价里**的单价。
type saleBasisItem struct {
	Label     string `json:"label"`
	UsageKey  string `json:"usage_key"`
	Measure   string `json:"measure"`
	Currency  string `json:"currency"`
	Condition string `json:"condition"`
	UnitPrice string `json:"unit_price"`
}

// saleBasisDTO 是弹窗一次读全的载荷。
//
// Available=false 时前端不显示按钮（对齐原型：没有有效价格依据就不给入口），
// Reason 只用于排查/提示，不给用户看技术细节。
type saleBasisDTO struct {
	Available       bool   `json:"available"`
	Reason          string `json:"reason,omitempty"`
	StandardModelID string `json:"standard_model_id"`
	ModelName       string `json:"model_name"`
	Coefficient     string `json:"coefficient"`
	// BasisKind 本期恒为 OFFICIAL；商业基准上线后加 COMMERCIAL。
	BasisKind string `json:"basis_kind"`
	// BasisNote 是给人看的一句话，说明这次基准是什么、缺什么。
	BasisNote string `json:"basis_note"`
	// PriceSource 标明价格表来自哪里：QUOTE_FROZEN（报价冻结值）/ OFFICIAL（标准模型当前官方价）。
	// 前端要照它写提示，别自己猜。
	PriceSource string            `json:"price_source"`
	Currency    string            `json:"currency"`
	CheckedAt   string            `json:"checked_at"`
	Sources     []saleBasisSource `json:"sources"`
	Items       []saleBasisItem   `json:"items"`
	// 依据的报价版本：便于人工核对「这张表来自哪一版」。
	QuoteID         string `json:"quote_id"`
	QuoteVersionNo  int    `json:"quote_version_no"`
	QuoteExportedAt string `json:"quote_exported_at"`
}

// officialPriceItem 是 standard_model.price_items 的元素（官方计费项）。
type officialPriceItem struct {
	ItemKey      string `json:"item_key"`
	Label        string `json:"label"`
	TaskType     string `json:"task_type"`
	Amount       string `json:"amount"`
	Currency     string `json:"currency"`
	UnitCode     string `json:"unit_code"`
	UnitQuantity string `json:"unit_quantity"`
	Condition    string `json:"condition"`
}

// officialSource 是 standard_model.sources 的元素。
type officialSource struct {
	Label string `json:"label"`
	URL   string `json:"url"`
	Kind  string `json:"source_kind"`
}

// saleBasis 读某客户在某标准模型上的销售计费依据。
//
// 可见性：客户对全部内部角色可见（2026-12-11「看全开」），不再按归属销售过滤。
func (rt *CustomerWorkspaceRuntime) saleBasis(ctx context.Context, op *middleware.Operator, customerID, modelID int64, platform string) (*saleBasisDTO, error) {
	dto := &saleBasisDTO{StandardModelID: strconv.FormatInt(modelID, 10), BasisKind: "OFFICIAL", Sources: []saleBasisSource{}, Items: []saleBasisItem{}}

	// 1) 客户归属（行级过滤） + 模型官方资料
	var ownerID int64
	var name, checkedAt, priceItemsRaw, sourcesRaw string
	err := rt.raw.QueryRowContext(ctx, `
		SELECT COALESCE(cp.owner_sales_operator_id, 0), sm.name, COALESCE(sm.checked_at::text,''),
		       COALESCE(sm.price_items::text,'[]'), COALESCE(sm.sources::text,'[]')
		  FROM customer_profile cp
		  CROSS JOIN standard_model sm
		 WHERE cp.id=$1 AND sm.id=$2`, customerID, modelID).Scan(&ownerID, &name, &checkedAt, &priceItemsRaw, &sourcesRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errSaleBasisNotFound
	}
	if err != nil {
		return nil, err
	}
	dto.ModelName = name
	dto.CheckedAt = checkedAt

	var officialItems []officialPriceItem
	if json.Unmarshal([]byte(priceItemsRaw), &officialItems) != nil {
		officialItems = nil
	}
	var officialSources []officialSource
	if json.Unmarshal([]byte(sourcesRaw), &officialSources) != nil {
		officialSources = nil
	}
	byKey := make(map[string]officialPriceItem, len(officialItems))
	for _, item := range officialItems {
		byKey[item.ItemKey] = item
	}
	for _, source := range officialSources {
		if strings.TrimSpace(source.URL) == "" {
			continue
		}
		dto.Sources = append(dto.Sources, saleBasisSource{Label: source.Label, URL: source.URL})
	}

	// 已接入服务的生效价与接入列表同源。参考来源允许不同，按标准模型和平台对齐。
	var quoteID int64
	var versionNo int
	var exportedAt sql.NullTime
	var coefficient string
	err = rt.raw.QueryRowContext(ctx, `
		SELECT q.id, q.version_no, q.exported_at, qi.quotation_coefficient::text
          FROM customer_resource_link l
          LEFT JOIN resource actual ON actual.id=l.resource_id
          JOIN customer_quote q ON q.id=l.quote_id AND q.customer_id=l.customer_profile_id
          JOIN customer_quote_item qi ON qi.customer_quote_id=q.id
          JOIN resource r ON r.id=qi.resource_id AND r.standard_model_id=l.standard_model_id AND r.region=COALESCE(actual.region,q.exported_snapshot->'lines'->0->>'region') AND ($3='' OR r.region=$3)
         WHERE l.customer_profile_id=$1 AND l.standard_model_id=$2 AND NOT l.archived AND qi.quotation_coefficient IS NOT NULL
         ORDER BY (l.state='ACTIVE') DESC,l.id,qi.id DESC
		 LIMIT 1`, customerID, modelID, platform).Scan(&quoteID, &versionNo, &exportedAt, &coefficient)
	if errors.Is(err, sql.ErrNoRows) {
		dto.Reason = "该客户还没有这个模型的报价系数"
		return dto, nil
	}
	if err != nil {
		return nil, err
	}
	dto.Coefficient = coefficient
	dto.QuoteID = strconv.FormatInt(quoteID, 10)
	dto.QuoteVersionNo = versionNo
	if exportedAt.Valid {
		dto.QuoteExportedAt = timeText(exportedAt)
	}

	// 3) 价格表：优先用该报价单里的冻结单价
	rows, err := rt.raw.QueryContext(ctx, `
		SELECT qi.price_item_key, qi.unit_price::text, qi.currency,
               COALESCE((q.snapshot->'pricing_basis'->(qi.resource_id::text || ':' || qi.price_item_key))::text, '{}')
          FROM customer_quote_item qi JOIN customer_quote q ON q.id=qi.customer_quote_id
		  JOIN resource r ON r.id = qi.resource_id
		 WHERE qi.customer_quote_id=$1 AND r.standard_model_id=$2
		 ORDER BY qi.price_item_key`, quoteID, modelID)
	if err != nil {
		return nil, err
	}
	frozen := make([]struct {
		key      string
		unit     string
		currency string
		basis    string
	}, 0, 8)
	for rows.Next() {
		var item struct {
			key      string
			unit     string
			currency string
			basis    string
		}
		if err := rows.Scan(&item.key, &item.unit, &item.currency, &item.basis); err != nil {
			rows.Close()
			return nil, err
		}
		frozen = append(frozen, item)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	if len(frozen) > 0 {
		dto.PriceSource = "QUOTE_FROZEN"
		for _, item := range frozen {
			var official officialPriceItem
			if err := json.Unmarshal([]byte(item.basis), &official); err != nil {
				return nil, err
			}
			if item.basis == "{}" {
				official = byKey[item.key]
			}
			entry := saleBasisItem{
				Label:     firstNonEmpty(official.Label, item.key),
				UsageKey:  item.key,
				Currency:  firstNonEmpty(item.currency, official.Currency),
				Condition: official.Condition,
				Measure:   measureText(official.UnitQuantity, official.UnitCode),
				UnitPrice: item.unit,
			}
			dto.Items = append(dto.Items, entry)
		}
		if dto.Currency == "" && len(dto.Items) > 0 {
			dto.Currency = dto.Items[0].Currency
		}
	} else if len(officialItems) > 0 {
		// 报价单里没有逐项明细（历史数据/口径差异）：退回官方计费，并明确标注来源。
		dto.PriceSource = "OFFICIAL"
		for _, item := range officialItems {
			dto.Items = append(dto.Items, saleBasisItem{
				Label:     firstNonEmpty(item.Label, item.ItemKey),
				UsageKey:  item.ItemKey,
				Measure:   measureText(item.UnitQuantity, item.UnitCode),
				Currency:  item.Currency,
				Condition: item.Condition,
				UnitPrice: item.Amount,
			})
		}
		if len(dto.Items) > 0 {
			dto.Currency = dto.Items[0].Currency
		}
	}

	if len(dto.Items) == 0 {
		dto.Reason = "这个模型还没有可展示的价格依据（报价明细与官方计费都为空）"
		return dto, nil
	}
	dto.Available = true
	dto.BasisNote = "计价依据：官方计费；商业基准尚未确认"
	if dto.PriceSource == "QUOTE_FROZEN" {
		dto.BasisNote = "计价依据：报价时冻结的销售单价 + 官方计费条目；商业基准尚未确认"
	}
	return dto, nil
}

var errSaleBasisNotFound = errors.New("customer or standard model not found")

func measureText(quantity, unit string) string {
	quantity = strings.TrimSpace(quantity)
	unit = strings.TrimSpace(unit)
	switch {
	case quantity != "" && unit != "":
		return quantity + " " + unit
	case quantity != "":
		return quantity
	default:
		return unit
	}
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

// SaleBasis 是 HTTP 入口：GET /api/internal/customers/:id/models/:modelId/sale-basis
func (rt *CustomerWorkspaceRuntime) SaleBasis(c *gin.Context, op *middleware.Operator) {
	customerID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || customerID <= 0 {
		response.Error(c, apperr.ErrInvalidParams)
		return
	}
	modelID, err := strconv.ParseInt(c.Param("modelId"), 10, 64)
	if err != nil || modelID <= 0 {
		response.Error(c, apperr.ErrInvalidParams)
		return
	}
	dto, err := rt.saleBasis(c.Request.Context(), op, customerID, modelID, c.Query("platform"))
	if errors.Is(err, errSaleBasisNotFound) {
		response.Error(c, apperr.ErrNotFound)
		return
	}
	if err != nil {
		response.Error(c, apperr.ErrSystem)
		return
	}
	response.Success(c, dto)
}
