package customer

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

// QuoteForEdit 是「继续编辑」回填报价编辑器所需的数据。
//
// 为什么需要它：报价单落库后，编辑器手里没有明细，点「继续编辑」只能开一张空白单，
// 销售看到的就是「模型 0 个」。原型里继续编辑会把上次的模型、来源、折扣都带出来。
//
// 口径：明细按「供应来源（resource）」分组，一组就是编辑器里的一行；
// 行内价项带官方价（amount）与已存单价（unit_price），前端据此反算报价系数与毛利率。
type QuoteForEdit struct {
	QuoteNo          string     `json:"quote_no,omitempty"`
	CommercialTerms  string     `json:"commercial_terms"`
	SnapshotConflict bool       `json:"snapshot_conflict,omitempty"`
	HasSnapshot      bool       `json:"has_snapshot"`
	ID               int64      `json:"id"`
	CustomerID       int64      `json:"customer_id"`
	CustomerName     string     `json:"customer_name"`
	VersionNo        int        `json:"version_no"`
	Status           string     `json:"status"`
	OurCompany       string     `json:"our_company"`
	ValidUntil       *time.Time `json:"valid_until"`
	// Lines 只含资源口径明细；SKU 口径的老单没有 resource_id，无法回填到资源口径编辑器，
	// 会进 SkippedItems（前端据此提示「有 N 条老口径明细未带出」）。
	Lines        []QuoteForEditLine `json:"lines"`
	SkippedItems int                `json:"skipped_items"`
}

// QuoteForEditLine 是编辑器里的一行：一个模型 + 一个供应来源。
type QuoteForEditLine struct {
	EvidenceInvalid bool   `json:"evidence_invalid,omitempty"`
	ApprovalBusy    bool   `json:"approval_busy,omitempty"`
	AmountBaseKey   string `json:"amount_base_key,omitempty"`
	ResourceID      int64  `json:"resource_id"`
	StandardModelID int64  `json:"standard_model_id"`
	ModelName       string `json:"model_name"`
	OfficialID      string `json:"official_id"`
	Company         string `json:"company"`
	ModelType       string `json:"model_type"`
	SupplierID      int64  `json:"supplier_id"`
	SupplierName    string `json:"supplier_name"`
	SupplierModel   string `json:"supplier_model"`
	Region          string `json:"region"`
	// Coefficient 是采购系数（资源的成本折扣），不是客户报价系数。
	Coefficient string `json:"coefficient"`
	// QuotationCoefficient 是对外报价系数（000068 起落库，编辑器填的原值）。
	// 为空表示历史单据没记录——前端只能用「单价 ÷ 官方价」兜一个初值，仅用于编辑。
	QuotationCoefficient string `json:"quotation_coefficient"`
	// PricingMode 该行的计价方式（需求 06）：COEFFICIENT / AMOUNT。老单兜底为 COEFFICIENT。
	PricingMode string `json:"pricing_mode"`
	// AmountInput 金额模式填的销售金额原值；系数模式为空串（老单也空，前端提示"原单未记录金额"）。
	AmountInput string `json:"amount_input"`
	// 来源最近一次测试结果：报价行里直接摆连通/RPS/TPS/缓存命中率。
	// 回填老单也要看得到「这个来源当初跑得怎么样」，不能因为是从库里读的就空着。
	TestConnectionMS string                  `json:"test_connection_ms"`
	TestRPS          string                  `json:"test_rps"`
	TestTPS          string                  `json:"test_tps"`
	TestCacheHitRate string                  `json:"test_cache_hit_rate"`
	PriceItems       []QuoteForEditPriceItem `json:"price_items"`
}

// QuoteForEditPriceItem 是行内的一个价项：官方价 + 这张单已经报的单价。
type QuoteForEditPriceItem struct {
	Condition    string `json:"condition"`
	ItemKey      string `json:"item_key"`
	Label        string `json:"label"`
	Amount       string `json:"amount"`
	Currency     string `json:"currency"`
	UnitCode     string `json:"unit_code"`
	UnitQuantity string `json:"unit_quantity"`
	// UnitPrice / FloorPrice 是这张报价单落库时的值（快照），回填时原样带回。
	UnitPrice  string `json:"unit_price"`
	FloorPrice string `json:"floor_price"`
	// OfficialPrice 官方基准价（设计 §5.1 的新字段名）；Amount 是它的旧名，两者同值，
	// 保留旧的避免老前端读不到。
	OfficialPrice string `json:"official_price"`
	// PurchasePrice 采购价 = 官方价 × 采购系数；SalePrice 销售价 = 官方价 × 销售系数。
	// 两个都是"同一价项的两个值"，币种/单位/基数相同。
	PurchasePrice string `json:"purchase_price"`
	SalePrice     string `json:"sale_price"`
	// GrossMargin 毛利率（两位小数的百分数，如 "4.08"；缺依据时为空串）。
	GrossMargin string `json:"gross_margin"`
	// MarginBasis COEFFICIENT_DIFF / PENDING（缺采购价或官方价 → 前端显示「待核对」）。
	MarginBasis string `json:"margin_basis"`
}

// GetQuoteForEdit 读一张报价单用于继续编辑（M9:V + 行级数据域）。
func (s *Service) GetQuoteForEdit(ctx context.Context, quoteID int64, scope OwnerScope) (*QuoteForEdit, error) {
	if s == nil || s.store == nil {
		return nil, fmt.Errorf("客户仓储不可用")
	}
	if quoteID <= 0 {
		return nil, ErrQuoteNotFound
	}
	quote, err := s.store.LoadQuoteForEdit(ctx, quoteID)
	if err != nil {
		return nil, fmt.Errorf("load quote for edit: %w", err)
	}
	if quote == nil {
		return nil, ErrQuoteNotFound
	}
	// 行级数据域：和审批/特价一样，越域按 403 处理，不能靠前端藏按钮。
	found, inScope, err := s.store.CheckCustomerScope(ctx, quote.CustomerID, scope)
	if err != nil {
		return nil, fmt.Errorf("check customer scope: %w", err)
	}
	if !found {
		return nil, ErrCustomerNotFound
	}
	if !inScope {
		return nil, ErrCustomerOutOfScope
	}
	// 需求 06：补齐采购价/销售价/毛利（纯计算，缺依据显示「待核对」）。
	DecorateQuoteForEditPricing(quote)
	return quote, nil
}

// DecorateQuoteForEditPricing 给编辑用的每一行补齐「采购价 / 销售价 / 毛利」与计价方式兜底（需求 06）。
//
// 放在领域层而不是仓储：这是纯计算，用同一套 quote_calc 的口径，
// 与保存时服务端的重算校验天然一致（否则界面显示 4.08%、服务端算出 4.06% 就说不清）。
//
// 缺依据时**不编数字**：官方价或采购系数缺失 → MarginBasis=PENDING、GrossMargin 留空，
// 前端显示「待核对」。显示 0 会被读成"毛利为零"，那是完全不同的一件事。
func DecorateQuoteForEditPricing(quote *QuoteForEdit) {
	if quote == nil {
		return
	}
	for lineIndex := range quote.Lines {
		line := &quote.Lines[lineIndex]
		mode := strings.ToUpper(strings.TrimSpace(line.PricingMode))
		if mode != QuotePricingAmount {
			// 老单（列为 NULL/空）一律按系数模式，符合迁移里"历史数据全部 COEFFICIENT"的口径。
			mode = QuotePricingCoefficient
		}
		line.PricingMode = mode

		purchaseCoef, purchaseOK := parsePositive(line.Coefficient)
		saleCoef, saleOK := parsePositive(line.QuotationCoefficient)
		for itemIndex := range line.PriceItems {
			item := &line.PriceItems[itemIndex]
			official, officialOK := parsePositive(item.Amount)
			item.OfficialPrice = item.Amount
			if !officialOK {
				item.MarginBasis = MarginBasisPending
				continue
			}
			var purchase decimal.Decimal
			if item.PurchasePrice != "" {
				cost, err := decimal.NewFromString(item.PurchasePrice)
				if err != nil || cost.IsNegative() {
					item.MarginBasis = MarginBasisPending
					continue
				}
				purchase = cost
			} else if purchaseOK {
				purchase = PurchasePrice(official, purchaseCoef)
				item.PurchasePrice = trimDecimalText(purchase.StringFixed(priceScale))
			}
			// 销售价优先用落库的单价（那是客户实际看到的数）；没有才用系数乘。
			sale := decimal.Zero
			if stored, ok := parsePositive(item.UnitPrice); ok {
				sale = stored
			} else if saleOK {
				sale = SalePrice(official, saleCoef)
			}
			if sale.IsPositive() {
				item.SalePrice = trimDecimalText(sale.StringFixed(priceScale))
			}
			margin, ok := GrossMarginPercent(sale, purchase, (purchaseOK || item.PurchasePrice != "") && sale.IsPositive())
			if !ok {
				item.MarginBasis = MarginBasisPending
				continue
			}
			item.GrossMargin = margin.StringFixed(2)
			item.MarginBasis = MarginBasisCoefficientDiff
		}
	}
}

// parsePositive 解析十进制字符串并要求 > 0；失败返回 ok=false（调用方按"缺依据"处理）。
func parsePositive(raw string) (decimal.Decimal, bool) {
	value, err := decimal.NewFromString(strings.TrimSpace(raw))
	if err != nil || !value.IsPositive() {
		return decimal.Zero, false
	}
	return value, true
}
