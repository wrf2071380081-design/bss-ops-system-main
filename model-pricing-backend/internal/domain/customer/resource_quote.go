// Package customer 的 resource_quote.go：客户报价的资源口径（RESOURCE）。
//
// 背景：客户报价原先只认 model_sku（定价域口径）。但我们真正卖出去的是
// 「某供应商在某区域提供的某个标准模型」——即供应域的 resource（带采购系数、
// 正式配置、测试证据、可报价状态）。两侧模型集当前不重叠，resource 无法反推 sku，
// 所以报价明细要直接记 resource_id（迁移 000048）。
//
// 成本口径（与定价域 SKU 口径并列，不是替换）：
//   - 资源口径 unit_cost = 官方价项金额 × 采购系数（供应域口径：采购系数即供应商报价折扣）
//   - floor = unit_cost / (1 - min_gross_margin)，复用 cost.Floor 同一份公式
//   - 老 SKU 口径仍读 cost_baseline，不受影响
//
// 边界：
//   - 候选只给供应域判定「可报价」的资源（ADMITTED + 正式配置已确认 + 测试证据有效 +
//     模型就绪），不在这里重算一遍可报价判定，避免两处口径漂移。
//   - 资源明细带 price_item_key：官方价分项（text_input / text_output …）的键。
package customer

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

// QuoteTypeResource 按供应资源出单（候选=已接入且可报价的资源）。
const QuoteTypeResource = "RESOURCE"

// 领域错误。
var (
	ErrResourceStoreUnavailable = errors.New("资源口径报价依赖不可用")
	ErrResourceNotQuotable      = errors.New("资源不可报价（未接入、正式配置未确认、测试证据无效或模型未就绪）")
	ErrResourcePriceItem        = errors.New("资源没有该官方价项")
	ErrResourceDuplicate        = errors.New("同一资源不能重复出现在一张报价单里")
	// ErrResourceRegionMismatch 报价资源与客户所在区域不一致：
	// 海外客户只能报海外资源、国内客户只能报国内资源。
	ErrResourceRegionMismatch = errors.New("报价资源与客户所在区域不一致")
)

// ResourceQuoteCandidate 是报价候选资源（一行一条可报价资源）。
type ResourceQuoteCandidate struct {
	StandardModelID string   `json:"standard_model_id"`
	ResourceType    string   `json:"resource_type"`
	ResourceID      int64    `json:"resource_id"`
	ModelName       string   `json:"model_name"`
	OfficialID      string   `json:"official_id"`
	Company         string   `json:"company"`
	ModelType       string   `json:"model_type"`
	SupplierID      int64    `json:"supplier_id"`
	SupplierName    string   `json:"supplier_name"`
	Region          string   `json:"region"`
	SupplierModel   string   `json:"supplier_model_id"`
	Coefficient     string   `json:"coefficient"`
	BlockedReasons  []string `json:"blocked_reasons,omitempty"`
	// PriceItems 是该资源的官方价项（键 + 金额 + 单位量），供前端按分项报价。
	PriceItems []ResourcePriceItem `json:"price_items"`
	// 来源最近一次测试结果：原型报价行里直接摆出 连通/RPS/TPS/缓存命中率，
	// 销售当场就能判断这个来源稳不稳。没有报告的来源为空串（前端显示「未记录」）。
	TestConnectionMS string                     `json:"test_connection_ms,omitempty"`
	TestRPS          string                     `json:"test_rps,omitempty"`
	TestTPS          string                     `json:"test_tps,omitempty"`
	TestCacheHitRate string                     `json:"test_cache_hit_rate,omitempty"`
	TestCacheStatus  string                     `json:"test_cache_status,omitempty"`
	Connectivity     *ResourceQuoteConnectivity `json:"connectivity,omitempty"`
}

type ResourceQuoteConnectivity struct {
	Passed       bool    `json:"passed"`
	ConnectionMS *string `json:"connection_ms"`
}

// ResourcePriceItem 是候选资源上的一个官方价项。
type ResourcePriceItem struct {
	Condition    string `json:"condition"`
	ItemKey      string `json:"item_key"`
	Label        string `json:"label"`
	TaskType     string `json:"task_type"`
	Amount       string `json:"amount"`
	Currency     string `json:"currency"`
	UnitCode     string `json:"unit_code"`
	UnitQuantity string `json:"unit_quantity"`
	// UnitCost 是采购成本 = Amount × Coefficient（同 unit_quantity 口径）。
	UnitCost string `json:"unit_cost"`
}

// ResourceQuoteCandidatePage 是候选资源分页。
type ResourceQuoteCandidatePage struct {
	List  []ResourceQuoteCandidate `json:"list"`
	Total int64                    `json:"total"`
	Page  int                      `json:"page"`
	Size  int                      `json:"size"`
}

// ResourceQuoteItemInput 是一条资源口径报价明细的输入。
type ResourceQuoteItemInput struct {
	ResourceID   int64  `json:"resource_id"`
	PriceItemKey string `json:"price_item_key"`
	UnitPrice    string `json:"unit_price"` // decimal 字符串
	// Coefficient 对外报价系数（销售在编辑器里填的原值，decimal 字符串）。
	// 必填：系数是报价单的主数据，单价只是「官方价 × 系数」的派生结果，
	// 缺了它导出时无法还原客户当初承诺的报价。
	Coefficient string `json:"coefficient"`
	// PricingMode 该行的计价方式（需求 06）：COEFFICIENT（默认）/ AMOUNT。
	// 空 = COEFFICIENT，兼容没升级的前端。
	PricingMode string `json:"pricing_mode,omitempty"`
	// AmountInput 金额模式下用户填的销售金额原值；系数模式为 NULL。
	// 服务端**按它重算**系数与单价，不采信前端算好的值。
	AmountInput string `json:"amount_input,omitempty"`
}

// ResourceQuoteStore 是资源口径报价需要的只读端口。
//
// 候选与可报价判定归供应域所有；这里只声明客户域需要的最小形状，
// 由供应域适配器实现（见 internal/api/supply_resource_quote.go）。
type ResourceQuoteStore interface {
	// ListResourceQuoteCandidates 列出可报价资源候选（供应域已判可报价的）。
	// region 非空时只返回该部署区域的资源：海外客户只能报海外资源、国内客户只能报国内资源，
	// 混选会让报价单出现「海外客户买国内节点」这种不成立的组合。
	ListResourceQuoteCandidates(ctx context.Context, keyword, region string, page, size int) (*ResourceQuoteCandidatePage, error)
	// LoadResourceQuoteItems 按 (resource_id, price_item_key) 取采购成本口径。
	// 找不到 → ErrResourceNotQuotable / ErrResourcePriceItem。
	LoadResourceQuoteItems(ctx context.Context, refs []ResourceQuoteItemInput) (map[string]ResourceQuoteItem, error)
}

// ResourceQuoteItem 是资源口径明细的成本口径快照。
type ResourceQuoteItem struct {
	ModelVersion     uint64 `json:"model_version,omitempty"`
	ResourceRevision uint64 `json:"resource_revision,omitempty"`
	OfficialID       string `json:"official_id,omitempty"`
	Label            string `json:"label"`
	Condition        string `json:"condition"`
	UnitCode         string `json:"unit_code"`
	UnitQuantity     string `json:"unit_quantity"`
	ResourceID       int64  `json:"resource_id"`
	PriceItemKey     string `json:"price_item_key"`
	Amount           string `json:"amount"`      // 官方价
	Coefficient      string `json:"coefficient"` // 采购系数
	UnitCost         string `json:"unit_cost"`   // Amount × Coefficient
	Currency         string `json:"currency"`
	ModelName        string `json:"model_name"`
	SupplierName     string `json:"supplier_name"`
	// Region 资源部署区域（CN / OVERSEAS），用于校验「报价与客户同区域」。
	Region string `json:"region"`
}

// resourceQuoteKey 是明细去重与回查的稳定键。
func resourceQuoteKey(resourceID int64, priceItemKey string) string {
	return fmt.Sprintf("%d:%s", resourceID, priceItemKey)
}

// ResourceUnitCost 纯函数：采购成本 = 官方价项金额 × 采购系数。
//
// 系数与官方价项金额必须同 unit_quantity 口径（供应域已保证）。金额一律 decimal，
// 不用 float64；乘法结果截到 8 位，与 customer_quote_item 的 numeric(20,8) 落库一致。
func ResourceUnitCost(amount, coefficient string) (decimal.Decimal, error) {
	price, err := decimal.NewFromString(strings.TrimSpace(amount))
	if err != nil {
		return decimal.Zero, fmt.Errorf("解析官方价 %q: %w", amount, err)
	}
	factor, err := decimal.NewFromString(strings.TrimSpace(coefficient))
	if err != nil {
		return decimal.Zero, fmt.Errorf("解析采购系数 %q: %w", coefficient, err)
	}
	if price.IsNegative() || factor.IsNegative() {
		return decimal.Zero, errors.New("官方价与采购系数不能为负")
	}
	return price.Mul(factor).Truncate(8).Round(8), nil
}

// BuildResourceQuoteFloor 纯函数：资源口径 floor = 采购成本 / (1 - 最低毛利)。
// 与 SKU 口径共用 cost.Floor 同一份公式，只是 unit_cost 来源不同。
func BuildResourceQuoteFloor(unitCost decimal.Decimal, minGrossMargin decimal.Decimal) (decimal.Decimal, error) {
	return CalcFloor(unitCost, minGrossMargin)
}

// ResourceFloorViolation 是资源口径的 floor 违规明细（409 响应体）。
type ResourceFloorViolation struct {
	ResourceID   int64  `json:"resource_id"`
	PriceItemKey string `json:"price_item_key"`
	ModelName    string `json:"model_name"`
	SupplierName string `json:"supplier_name"`
	UnitPrice    string `json:"unit_price"`
	FloorPrice   string `json:"floor_price"`
}

// ResourceQuoteFloorError 是资源口径 floor 校验失败（携带违规明细给 409 响应）。
type ResourceQuoteFloorError struct {
	Violations []ResourceFloorViolation
}

// Error 实现 error 接口（与 SKU 口径同一句话）。
func (e *ResourceQuoteFloorError) Error() string {
	return fmt.Sprintf("%s（违规 %d 项）", ErrBelowFloor.Error(), len(e.Violations))
}

// Unwrap 让 errors.Is(err, ErrBelowFloor) 命中。
func (e *ResourceQuoteFloorError) Unwrap() error { return ErrBelowFloor }

// GenerateResourceQuote 生成资源口径客户报价（M9:E + 幂等）。
//
// 步骤：
//  1. 归属校验：客户必须在操作员数据域内（与 SKU 口径同一位置）。
//  2. items：每条是 (resource_id, price_item_key, unit_price)；同资源不同价项算两条，
//     同一资源同一价项重复 → ErrResourceDuplicate。
//  3. 取成本口径：供应域按 (resource_id, price_item_key) 给官方价 × 采购系数；
//     资源不可报价 → ErrResourceNotQuotable；没有该价项 → ErrResourcePriceItem。
//  4. floor 校验：unit_price < floor → ResourceQuoteFloorError（errors.Is 命中 ErrBelowFloor）。
//  5. 落库：customer_quote_item 写 resource_id + price_item_key，sku_id 留 NULL。
//
// 与 SKU 口径的关系：两者并存，不是替换。APPLY/CLONE/TEMP 仍是 SKU 口径，
// RESOURCE 是新增的第四条路径，用于「按供应资源出单」。
func (s *Service) GenerateResourceQuote(ctx context.Context, in GenerateResourceQuoteInput, scope OwnerScope, operatorID int64, requestID string) (*GeneratedQuote, error) {
	prepared, err := s.prepareResourceQuote(ctx, in, scope)
	if err != nil {
		return nil, err
	}
	if len(prepared.violations) > 0 {
		return nil, &ResourceQuoteFloorError{Violations: prepared.violations}
	}
	res, err := s.store.GenerateQuoteTx(ctx, prepared.tx, operatorID, requestID)
	if err != nil {
		return nil, fmt.Errorf("generate quote tx: %w", err)
	}
	return res, nil
}

type QuotePreviewLine struct {
	UnitCode             string `json:"unit_code"`
	UnitQuantity         string `json:"unit_quantity"`
	ResourceID           int64  `json:"resource_id"`
	PriceItemKey         string `json:"price_item_key"`
	ModelName            string `json:"model_name"`
	Currency             string `json:"currency"`
	UnitPrice            string `json:"unit_price"`
	RequiresSpecialPrice bool   `json:"requires_special_price"`
}

type preparedResourceQuote struct {
	tx         GenerateQuoteTxInput
	lines      []QuotePreviewLine
	violations []ResourceFloorViolation
}

func (s *Service) PreviewResourceQuote(ctx context.Context, in GenerateResourceQuoteInput, scope OwnerScope) ([]QuotePreviewLine, error) {
	prepared, err := s.prepareResourceQuote(ctx, in, scope)
	if err != nil {
		return nil, err
	}
	return prepared.lines, nil
}

func (s *Service) prepareResourceQuote(ctx context.Context, in GenerateResourceQuoteInput, scope OwnerScope) (*preparedResourceQuote, error) {
	if s == nil || s.store == nil || s.resources == nil {
		return nil, ErrResourceStoreUnavailable
	}
	if len(in.Items) == 0 {
		return nil, fmt.Errorf("%w：items 不能为空", ErrInvalidQuoteType)
	}
	found, allowed, err := s.store.CheckCustomerWritable(ctx, in.CustomerID, scope)
	if err != nil {
		return nil, fmt.Errorf("check customer writable: %w", err)
	}
	if !found {
		return nil, ErrCustomerNotFound
	}
	if !allowed {
		return nil, ErrCustomerOutOfScope
	}
	levelCode, ownerSalesID, err := s.store.LoadCustomerLevel(ctx, in.CustomerID)
	if err != nil {
		return nil, fmt.Errorf("load customer level: %w", err)
	}
	_ = levelCode
	// 以本次报价的业务平台校验每条资源，主体注册地不限制计价平台。
	customerRegion := strings.ToUpper(strings.TrimSpace(in.Platform))
	if customerRegion == "" {
		// 旧调用未传业务平台时沿用原规则。
		customerRegion, err = s.store.LoadCustomerRegion(ctx, in.CustomerID)
		if err != nil {
			return nil, fmt.Errorf("load customer region: %w", err)
		}
	} else if customerRegion != "CN" && customerRegion != "OVERSEAS" {
		return nil, ErrResourceRegionMismatch
	}

	// 去重：同一 (resource_id, price_item_key) 只能出现一次。
	seen := map[string]bool{}
	refs := make([]ResourceQuoteItemInput, 0, len(in.Items))
	for _, it := range in.Items {
		if it.ResourceID <= 0 || strings.TrimSpace(it.PriceItemKey) == "" {
			return nil, fmt.Errorf("%w：resource_id 与 price_item_key 必填", ErrInvalidQuoteType)
		}
		key := resourceQuoteKey(it.ResourceID, it.PriceItemKey)
		if seen[key] {
			return nil, ErrResourceDuplicate
		}
		seen[key] = true
		refs = append(refs, it)
	}

	bases, err := s.resources.LoadResourceQuoteItems(ctx, refs)
	if err != nil {
		return nil, fmt.Errorf("load resource quote items: %w", err)
	}

	margin, err := s.store.LoadMinGrossMargin(ctx)
	if err != nil {
		return nil, fmt.Errorf("load min_gross_margin: %w", err)
	}

	rows := make([]GenerateQuoteItemRow, 0, len(refs))
	violations := make([]ResourceFloorViolation, 0)
	lines := make([]QuotePreviewLine, 0, len(refs))
	for _, it := range refs {
		base, ok := bases[resourceQuoteKey(it.ResourceID, it.PriceItemKey)]
		if !ok {
			return nil, ErrResourceNotQuotable
		}
		if customerRegion != "" && (in.Platform != "" || base.Region != "") && !strings.EqualFold(customerRegion, base.Region) {
			return nil, fmt.Errorf("%w：资源 %d 在 %s，客户在 %s",
				ErrResourceRegionMismatch, it.ResourceID, base.Region, customerRegion)
		}
		unitPrice, perr := decimal.NewFromString(strings.TrimSpace(it.UnitPrice))
		if perr != nil {
			return nil, fmt.Errorf("解析 resource=%d 的 unit_price: %w", it.ResourceID, perr)
		}
		cost, cerr := decimal.NewFromString(base.UnitCost)
		if cerr != nil {
			return nil, fmt.Errorf("解析 resource=%d 的 unit_cost: %w", it.ResourceID, cerr)
		}
		floor, ferr := BuildResourceQuoteFloor(cost, margin)
		if ferr != nil {
			return nil, fmt.Errorf("floor resource=%d: %w", it.ResourceID, ferr)
		}
		coef, coefErr := decimal.NewFromString(strings.TrimSpace(it.Coefficient))
		if coefErr != nil || !coef.IsPositive() {
			return nil, fmt.Errorf("%w：resource=%d 的报价系数必填且须大于 0", ErrInvalidQuoteType, it.ResourceID)
		}
		// 需求 06：金额模式——**服务端按金额重算**系数与单价，不采信前端算好的值。
		//
		// 为什么不用前端传来的系数：它是 JS 用 BigInt 算的，虽然算法一致，
		// 但"算好的值"一旦可以直传，就等于把定价口径交给客户端。
		// 这里先重算，再与前端值比对（不一致 → 40002），最后用服务端结果落库。
		pricingMode := strings.ToUpper(strings.TrimSpace(it.PricingMode))
		amountInput := strings.TrimSpace(it.AmountInput)
		if pricingMode == QuotePricingAmount {
			reprice, rerr := ComputeAmountReprice(amountInput, base.Amount)
			if rerr != nil {
				return nil, fmt.Errorf("resource=%d：%w", it.ResourceID, rerr)
			}
			if verr := ValidateAmountQuote(amountInput, base.Amount, it.Coefficient, it.UnitPrice); verr != nil {
				return nil, fmt.Errorf("resource=%d：%w", it.ResourceID, verr)
			}
			// 用服务端重算的值落库（与前端一致时无差别，不一致时已被上面拦掉）。
			coef = decimal.RequireFromString(reprice.Coefficient)
			if p, perr := decimal.NewFromString(reprice.SalePrice); perr == nil {
				unitPrice = p
			}
		} else {
			// 系数模式沿用既有口径：系数与单价必须大致自洽（容差 1% 吸收前端取整误差），
			// 挡住"系数填 0.7、单价却按 3 倍给"这类错配——否则导出按系数、收钱按单价。
			official, aerr := decimal.NewFromString(strings.TrimSpace(base.Amount))
			if aerr != nil || official.IsNegative() || (official.IsZero() && !unitPrice.IsZero()) {
				return nil, fmt.Errorf("%w：resource=%d 缺少有效官方价或零价项被改价", ErrInvalidQuoteType, it.ResourceID)
			}
			if official.IsPositive() {
				expected := official.Mul(coef)
				if unitPrice.Sub(expected).Abs().Div(expected).GreaterThan(decimal.New(1, -2)) {
					return nil, fmt.Errorf("%w：resource=%d 单价与报价系数不一致（单价 %s，官方价 %s × 系数 %s = %s）",
						ErrInvalidQuoteType, it.ResourceID, unitPrice.String(),
						base.Amount, coef.String(), expected.StringFixed(8))
				}
			}
			pricingMode = QuotePricingCoefficient
			amountInput = ""
		}
		if unitPrice.LessThan(floor) {
			violations = append(violations, ResourceFloorViolation{
				ResourceID: it.ResourceID, PriceItemKey: it.PriceItemKey,
				ModelName: base.ModelName, SupplierName: base.SupplierName,
				UnitPrice: unitPrice.StringFixed(8), FloorPrice: floor.StringFixed(8),
			})
		}
		lines = append(lines, QuotePreviewLine{UnitCode: base.UnitCode, UnitQuantity: base.UnitQuantity, ResourceID: it.ResourceID, PriceItemKey: it.PriceItemKey, ModelName: base.ModelName, Currency: base.Currency, UnitPrice: unitPrice.StringFixed(8), RequiresSpecialPrice: unitPrice.LessThan(floor)})
		rows = append(rows, GenerateQuoteItemRow{
			ResourceID: it.ResourceID, PriceItemKey: it.PriceItemKey,
			Currency: base.Currency, UnitPrice: unitPrice, FloorPrice: floor,
			QuotationCoefficient: coef.String(),
			PricingMode:          pricingMode,
			AmountInput:          amountInput,
		})
	}
	return &preparedResourceQuote{lines: lines, violations: violations, tx: GenerateQuoteTxInput{
		CustomerID:      in.CustomerID,
		QuoteType:       QuoteTypeResource,
		ValidUntil:      in.ValidTo,
		OwnerSalesID:    ownerSalesID,
		OurCompany:      strings.TrimSpace(in.OurCompany),
		ExportSource:    in.ExportSource,
		CommercialTerms: strings.TrimSpace(in.CommercialTerms),
		PricingBasis:    bases,
		Items:           rows,
	}}, nil
}

// GenerateResourceQuoteInput 是资源口径报价的输入。
type GenerateResourceQuoteInput struct {
	ExportSource    bool       `json:"export_source,omitempty"`
	CommercialTerms string     `json:"commercial_terms,omitempty"`
	Platform        string     `json:"platform,omitempty"`
	CustomerID      int64      `json:"customer_id"`
	ValidTo         *time.Time `json:"valid_to,omitempty"`
	// OurCompany 我方签约主体：报价信息里手填，随单落库。
	OurCompany string                   `json:"our_company,omitempty"`
	Items      []ResourceQuoteItemInput `json:"items"`
}

// ListResourceQuoteCandidates 列出报价候选资源（可报价的资源）。
//
// region 为空表示不限制区域（兼容旧调用）；下单方应以客户所在区域传入，
// 保证「海外客户只能报海外资源、国内客户只能报国内资源」。
func (s *Service) ListResourceQuoteCandidates(ctx context.Context, keyword, region string, page, size int) (*ResourceQuoteCandidatePage, error) {
	if s == nil || s.resources == nil {
		return nil, ErrResourceStoreUnavailable
	}
	if page <= 0 {
		page = 1
	}
	if size <= 0 || size > 200 {
		size = 20
	}
	return s.resources.ListResourceQuoteCandidates(ctx, keyword, strings.TrimSpace(region), page, size)
}

// QuoteCoefficient 纯函数：客户报价系数 = 客户单价 ÷ 官方价。
//
// 为什么单独成一个函数：审批详情要把「这次报价打了几折」摆在模型行上，
// 而单价（2.266668 / 11.33334）本身看不出贵贱——得对上官方价（3 / 15）才知道是 0.7556。
//
// 口径：
//   - 保留 4 位小数（原型展示 0.650 这种 3 位，4 位够区分又不丢精度）。
//   - 官方价缺失或 <= 0（老价目没快照、SKU 口径）时返回空串，不编造系数。
//   - 不校验「是否高于采购系数」：那是毛利红线，由 floor_price 在报价环节把关，
//     审批环节只负责把事实摆出来。
func QuoteCoefficient(price, amount string) string {
	p, err := decimal.NewFromString(strings.TrimSpace(price))
	if err != nil || p.IsNegative() {
		return ""
	}
	a, err := decimal.NewFromString(strings.TrimSpace(amount))
	if err != nil || !a.IsPositive() {
		return ""
	}
	return p.Div(a).Round(4).String()
}

func (s *Service) CustomerQuoteCandidates(ctx context.Context, customerID int64, scope OwnerScope, keyword string, page, size int) (*ResourceQuoteCandidatePage, error) {
	found, allowed, err := s.store.CheckCustomerScope(ctx, customerID, scope)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, ErrCustomerNotFound
	}
	if !allowed {
		return nil, ErrCustomerOutOfScope
	}
	region, err := s.store.LoadCustomerRegion(ctx, customerID)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(region) == "" {
		return nil, ErrResourceRegionMismatch
	}
	return s.ListResourceQuoteCandidates(ctx, keyword, region, page, size)
}
