// Package repo 的 customer_special.go：9b 特价审批 + 刷新 + 导出（SQL 读取与事务写入）。
//
// 红线：
//   - 不可变版本（红线 3）：customer_quote 刷新 = 同事务新版本 INSERT + 旧版本 EXPIRED。
//     禁止原地 UPDATE unit_price / floor_price。
//   - 事务边界（红线 8）：单事务内 DML + audit_log，跨表；事件出站用 event_outbox。
//   - 行级过滤（红线 7）：detail 访问（导出 / 刷新 / 特价申请）按 customer_quote
//     .owner_sales_operator_id 做数据域校验，由 service 层在写库前调用
//     CheckQuoteOwnerScope 收口。9a 时期的"后台接口无需 scope"口径已被
//     docs/行级数据域过滤稽核报告-20261010.md §3.1 实测证伪（3 个 IDOR），见批次 2b。
package repo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"model_bss/internal/domain/customer"
	"model_bss/internal/infra/db"
)

// CustomerSpecialRepo 提供 9b 的 SQL 能力。
//
// 命名特意与 9a 的 customer.Store 隔离（不并入既有接口——防止一个接口拖太多方法
// 破坏可测性），在 cmd/server/main.go 装配时把 repo 同时挂到 customer.NewService
// 与 customer.NewSpecialPriceService/NewRefreshService/NewExportService（同一进程
// 共享 *CustomerRepo 实例——它实现了所有所需接口的最小集）。
type CustomerSpecialRepo struct {
	base  *gorm.DB
	audit *AuditRepo
}

// NewCustomerSpecialRepo 构造。
func NewCustomerSpecialRepo(base *gorm.DB) *CustomerSpecialRepo {
	return &CustomerSpecialRepo{base: base, audit: NewAuditRepo(base)}
}

func (r *CustomerSpecialRepo) txOf(ctx context.Context) *gorm.DB {
	if tx := db.FromContext(ctx); tx != nil {
		return tx
	}
	return r.base
}

// MarkQuoteExported 记录「这份报价已经对外导出」——原型口径「导出即定稿」。
//
// 单独落一个时间戳而不是改 status：去掉报价审批后 status 不再表达"能不能对外"，
// 历史报价表要显示的是「最后导出时间」；客户「接入模型」的可开通候选也据此取。
// 重复导出只更新导出时间（同一份报价可以多次下载，定稿仍是同一版）。
func (r *CustomerSpecialRepo) MarkQuoteExported(ctx context.Context, quoteID, operatorID int64, requestID string) error {
	if quoteID <= 0 || operatorID <= 0 {
		return customer.ErrQuoteForExportNotFound
	}
	tx := r.txOf(ctx)
	result := tx.Exec(`UPDATE customer_quote
   SET exported_at = now(), exported_by = $1, updated_by = $1, request_id = NULLIF($2,'')
 WHERE id = $3`, operatorID, requestID, quoteID)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return customer.ErrQuoteForExportNotFound
	}
	// 导出是「对外发出价目」的动作，必须留痕（红线 10）。
	return r.audit.Record(db.WithDB(ctx, tx), AuditEntry{
		OperatorID: operatorID, OperatorRole: "STAFF",
		Action: "QUOTE_EXPORTED", TargetType: "CUSTOMER_QUOTE", TargetID: quoteID,
		SourceType: "HUMAN", RequestID: requestID,
		AfterValue: map[string]any{"quote_id": quoteID, "exported_at": time.Now().UTC().Format(time.RFC3339Nano)},
	})
}

// ============================================================
// 行级过滤 Scope（红线 7）
// ============================================================

// applyQuoteOwnerScope 把数据域过滤应用到「别名为 cq 的 customer_quote」查询上。
//
// 与 CustomerRepo.applyCustomerOwnerScope 同形态（照抄四种分支），差别只在表名与别名：
// 归属字段是 customer_quote.owner_sales_operator_id（销售归属），不是 customer_profile 的。
func applyQuoteOwnerScope(tx *gorm.DB, scope customer.OwnerScope) *gorm.DB {
	switch scope.DataScope {
	case "ALL":
		return tx
	case "DEPT", "DEPT_SUB":
		tx = tx.Joins("JOIN internal_staff os_ ON os_.id = cq.owner_sales_operator_id")
		if scope.DataScope == "DEPT" {
			return tx.Where("os_.org_unit_id = ?", scope.MyOrgID)
		}
		// DEPT_SUB：负责人可见下属整棵子树。
		if len(scope.ScopePaths) == 0 {
			return tx.Where("os_.org_unit_id = ?", scope.MyOrgID)
		}
		patterns := make([]string, 0, len(scope.ScopePaths))
		for _, p := range scope.ScopePaths {
			patterns = append(patterns, p+"%")
		}
		return tx.Joins("JOIN org_unit ou_ ON ou_.id = os_.org_unit_id").
			Where("ou_.path LIKE ANY(?)", patterns)
	default: // SELF
		return tx.Where("cq.owner_sales_operator_id = ?", scope.StaffID)
	}
}

// CheckQuoteOwnerScope 校验某条 customer_quote 是否落在数据域内。
//
// 形态照抄 CustomerRepo.CheckCustomerScope：先 WHERE id=? 判存在（found），
// 再同一行按数据域计数（inScope）——命中 0 行即越域。
// 调用方（三个 service）在 found=false 时按各自 NotFound 错误返回，inScope=false 时返回
// customer.ErrCustomerOutOfScope（→ 403）。
func (r *CustomerSpecialRepo) CheckQuoteOwnerScope(ctx context.Context, quoteID int64, scope customer.OwnerScope) (found bool, inScope bool, err error) {
	var cnt int64
	if err := r.txOf(ctx).Table("customer_quote cq").
		Where("cq.id = ?", quoteID).
		Count(&cnt).Error; err != nil {
		return false, false, fmt.Errorf("check quote exists: %w", err)
	}
	if cnt == 0 {
		return false, false, nil
	}
	var inScopeCnt int64
	tx := r.txOf(ctx).Table("customer_quote cq").Where("cq.id = ?", quoteID)
	tx = applyQuoteOwnerScope(tx, scope)
	if err := tx.Count(&inScopeCnt).Error; err != nil {
		return true, false, fmt.Errorf("check quote scope: %w", err)
	}
	return true, inScopeCnt > 0, nil
}

// ------------------------------------------------------------
// customer.SpecialPriceStore / RefreshStore / ExportStore 共用读取
// ------------------------------------------------------------

// quoteRowFull 是 customer_quote 的读侧行模型（含 special_price_status / refresh_diff）。
type quoteRowFull struct {
	ID                 int64      `gorm:"column:id"`
	CustomerID         int64      `gorm:"column:customer_id"`
	VersionNo          int        `gorm:"column:version_no"`
	Status             string     `gorm:"column:status"`
	QuoteType          string     `gorm:"column:quote_type"`
	SpecialPriceStatus *string    `gorm:"column:special_price_status"`
	ValidUntil         *time.Time `gorm:"column:valid_until"`
	// ExportedAt 导出即定稿时间（000101）。空 = 还没导出过。
	ExportedAt       *time.Time `gorm:"column:exported_at"`
	PriceBookVersion int        `gorm:"column:price_book_version"`
	OwnerSalesID     int64      `gorm:"column:owner_sales_operator_id"`
	OriginOwnerID    *int64     `gorm:"column:origin_owner_id"`
	OurCompany       string     `gorm:"column:our_company"`
}

func (quoteRowFull) TableName() string { return "customer_quote" }

// LoadQuote 读一行。
func (r *CustomerSpecialRepo) LoadQuote(ctx context.Context, quoteID int64) (*customer.QuoteRow, error) {
	var row quoteRowFull
	if err := r.txOf(ctx).Table("customer_quote").
		Select("id", "customer_id", "version_no", "status", "quote_type",
			"special_price_status", "valid_until", "exported_at", "price_book_version",
			"owner_sales_operator_id", "origin_owner_id", "our_company").
		Where("id = ?", quoteID).
		Take(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, fmt.Errorf("load customer_quote %d: %w", quoteID, err)
	}
	return &customer.QuoteRow{
		ID:                 row.ID,
		CustomerID:         row.CustomerID,
		VersionNo:          row.VersionNo,
		Status:             row.Status,
		QuoteType:          row.QuoteType,
		SpecialPriceStatus: row.SpecialPriceStatus,
		ValidUntil:         row.ValidUntil,
		ExportedAt:         row.ExportedAt,
		PriceBookVersion:   row.PriceBookVersion,
		OwnerSalesID:       row.OwnerSalesID,
		OurCompany:         row.OurCompany,
	}, nil
}

// quoteItemDetailRow 是 customer_quote_item 的读侧。
// sku_id 自迁移 000048 起可空（资源口径明细 sku_id 为 NULL），故用 *int64。
type quoteItemDetailRow struct {
	SKUID          *int64  `gorm:"column:sku_id"`
	ResourceID     *int64  `gorm:"column:resource_id"`
	PriceItemKey   *string `gorm:"column:price_item_key"`
	Currency       string  `gorm:"column:currency"`
	UnitPrice      string  `gorm:"column:unit_price"`
	FloorPrice     string  `gorm:"column:floor_price"`
	Region         string  `gorm:"column:region"`
	ModelName      string  `gorm:"column:model_name"`
	SupplierName   string  `gorm:"column:supplier_name"`
	OfficialAmount string  `gorm:"column:official_amount"`
	// QuotationCoefficient 对外报价系数（000068 起落库）；历史单据为空串。
	QuotationCoefficient string `gorm:"column:quotation_coefficient"`
}

// LoadQuoteItemsDetail 读明细（decimal 解析失败即报错，不静默吞——8a §8a-8 教训）。
//
// 除明细本身外，这里一并取出导出需要的三样东西（导出模板只要「模型名 + 对外报价」）：
//   - region：来自 resource.region，用于把模型分到「海外 / 国内」两张表；
//   - model_name：standard_model.name 优先，退回资源的模型名快照，SKU 口径退回 sku_code；
//   - official_amount：standard_model.price_items 中与 price_item_key 对应的官方价，
//     是算对外报价系数（unit_price ÷ 官方价）的分母。
//
// SKU 口径（sku_id 非空）没有 region 概念，region 留空由导出层跳过。
func (r *CustomerSpecialRepo) LoadQuoteItemsDetail(ctx context.Context, quoteID int64) ([]customer.QuoteItemDetail, error) {
	const query = `
SELECT cqi.sku_id,
       cqi.resource_id,
       cqi.price_item_key,
       cqi.currency,
       cqi.unit_price::text  AS unit_price,
       cqi.floor_price::text AS floor_price,
       COALESCE(r.region, '')                                              AS region,
       COALESCE(sm.name, r.standard_model_name_snapshot, ms.sku_code, '')  AS model_name,
       COALESCE(sp.name, '')                                               AS supplier_name,
       COALESCE(pi.amount, '')                                             AS official_amount,
       COALESCE(cqi.quotation_coefficient::text, '')                       AS quotation_coefficient
FROM customer_quote_item cqi
LEFT JOIN resource r        ON r.id  = cqi.resource_id
LEFT JOIN supplier sp       ON sp.id = r.supplier_id
LEFT JOIN standard_model sm ON sm.id = r.standard_model_id
LEFT JOIN model_sku ms      ON ms.id = cqi.sku_id
LEFT JOIN LATERAL (
    SELECT x ->> 'amount' AS amount
    FROM jsonb_array_elements(COALESCE(sm.price_items, '[]'::jsonb)) AS x
    WHERE x ->> 'item_key' = cqi.price_item_key
    LIMIT 1
) pi ON TRUE
WHERE cqi.customer_quote_id = ?
ORDER BY COALESCE(r.region, ''), model_name, COALESCE(cqi.price_item_key, '')`
	var rows []quoteItemDetailRow
	if err := r.txOf(ctx).Raw(query, quoteID).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("load customer_quote_item: %w", err)
	}
	out := make([]customer.QuoteItemDetail, 0, len(rows))
	for _, row := range rows {
		up, err := decimal.NewFromString(row.UnitPrice)
		if err != nil {
			return nil, fmt.Errorf("parse unit_price %q quote=%d: %w", row.UnitPrice, quoteID, err)
		}
		fp, err := decimal.NewFromString(row.FloorPrice)
		if err != nil {
			return nil, fmt.Errorf("parse floor_price %q quote=%d: %w", row.FloorPrice, quoteID, err)
		}
		item := customer.QuoteItemDetail{
			Currency:       row.Currency,
			UnitPrice:      up,
			FloorPrice:     fp,
			Region:         row.Region,
			ModelName:      row.ModelName,
			SupplierName:   row.SupplierName,
			OfficialAmount: row.OfficialAmount,
		}
		// numeric(10,6) 直接 cast 成 text 会带尾零（0.700000），统一走 decimal 去尾零。
		if row.QuotationCoefficient != "" {
			if d, derr := decimal.NewFromString(row.QuotationCoefficient); derr == nil {
				item.QuotationCoefficient = d.String()
			}
		}
		if row.SKUID != nil {
			item.SKUID = *row.SKUID
		}
		if row.ResourceID != nil {
			item.ResourceID = *row.ResourceID
		}
		if row.PriceItemKey != nil {
			item.PriceItemKey = *row.PriceItemKey
		}
		out = append(out, item)
	}
	return out, nil
}

// LoadCustomerLegalName 读 legal_subject.legal_name。
func (r *CustomerSpecialRepo) LoadCustomerLegalName(ctx context.Context, customerID int64) (string, error) {
	var name string
	if err := r.txOf(ctx).Table("customer_profile AS cp").
		Select("ls.legal_name").
		Joins("JOIN legal_subject ls ON ls.id = cp.subject_id").
		Where("cp.id = ?", customerID).
		Scan(&name).Error; err != nil {
		return "", fmt.Errorf("load customer legal_name %d: %w", customerID, err)
	}
	if name == "" {
		return "", fmt.Errorf("customer %d 无 legal_name（customer_profile 或 legal_subject 缺失）", customerID)
	}
	return name, nil
}

// LoadQuoteHeaderInfo 读报价详单表头要用的客户名、税率与报价人姓名。
//
// 报价单表本身只有 owner_sales_operator_id，税率在客户档案上，姓名在 internal_staff，
// 导出时一次查齐，避免在渲染层拼三次查询。
func (r *CustomerSpecialRepo) LoadQuoteHeaderInfo(ctx context.Context, customerID, ownerSalesID int64) (customer.QuoteHeaderInfo, error) {
	var row struct {
		LegalName string
		TaxRate   string
		OwnerName string
	}
	err := r.txOf(ctx).Table("customer_profile AS cp").
		Select("COALESCE(ls.legal_name,'') AS legal_name, COALESCE(cp.tax_rate::text,'') AS tax_rate, COALESCE(st.name,'') AS owner_name").
		Joins("LEFT JOIN legal_subject ls ON ls.id = cp.subject_id").
		Joins("LEFT JOIN internal_staff st ON st.id = ?", ownerSalesID).
		Where("cp.id = ?", customerID).
		Scan(&row).Error
	if err != nil {
		return customer.QuoteHeaderInfo{}, fmt.Errorf("load quote header %d: %w", customerID, err)
	}
	return customer.QuoteHeaderInfo{LegalName: row.LegalName, TaxRate: row.TaxRate, OwnerName: row.OwnerName}, nil
}

// LoadCurrentUnitCosts 读 cost_baseline.unit_cost（与 9a 的 customer.Store 同语义，独立写本 repo 避免循环）。
func (r *CustomerSpecialRepo) LoadCurrentUnitCosts(ctx context.Context, skuIDs []int64) (map[int64]customer.UnitCostInfo, error) {
	type costRow struct {
		SKUID           int64  `gorm:"column:sku_id"`
		UnitCost        string `gorm:"column:unit_cost"`
		Currency        string `gorm:"column:currency"`
		BaselineVersion int    `gorm:"column:baseline_version"`
	}
	if len(skuIDs) == 0 {
		return map[int64]customer.UnitCostInfo{}, nil
	}
	var rows []costRow
	// currency 从 cost_baseline 取；cost_component 的 baseline 外键是 cost_baseline_id。
	// 与 9a CustomerRepo.LoadCurrentUnitCosts 同口径（representCompJoin 骨架）。
	sql := `
SELECT cb.sku_id,
       c.unit_cost AS unit_cost,
       cb.currency AS currency,
       cb.version AS baseline_version
FROM cost_baseline cb
LEFT JOIN LATERAL (
    SELECT unit_cost FROM cost_component
     WHERE cost_baseline_id = cb.id
     ORDER BY CASE WHEN component_type='input' THEN 0 ELSE 1 END, component_type ASC
     LIMIT 1
) c ON TRUE
WHERE cb.sku_id IN (?) AND cb.is_current`
	if err := r.txOf(ctx).Raw(sql, skuIDs).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("load unit costs: %w", err)
	}
	out := make(map[int64]customer.UnitCostInfo, len(rows))
	for _, r2 := range rows {
		uc, err := decimal.NewFromString(r2.UnitCost)
		if err != nil {
			return nil, fmt.Errorf("parse unit_cost sku=%d %q: %w", r2.SKUID, r2.UnitCost, err)
		}
		out[r2.SKUID] = customer.UnitCostInfo{
			UnitCost: uc, Currency: r2.Currency, BaselineVersion: r2.BaselineVersion,
		}
	}
	return out, nil
}

// LoadMinGrossMargin 读 sys_config。
func (r *CustomerSpecialRepo) LoadMinGrossMargin(ctx context.Context) (decimal.Decimal, error) {
	var val string
	if err := r.txOf(ctx).Table("sys_config").
		Where("config_key = ?", "min_gross_margin").
		Select("config_value").
		Scan(&val).Error; err != nil {
		return decimal.Zero, fmt.Errorf("load min_gross_margin: %w", err)
	}
	if val == "" {
		return decimal.Zero, errors.New("sys_config min_gross_margin not found")
	}
	d, err := decimal.NewFromString(val)
	if err != nil {
		return decimal.Zero, fmt.Errorf("parse min_gross_margin %q: %w", val, err)
	}
	return d, nil
}

// ------------------------------------------------------------
// 特价：Request / Apply
// ------------------------------------------------------------

// RequestSpecialPriceTx 单事务：change_request + 2 步 approval_step + customer_quote.special_price_status='PENDING' + audit。
func (r *CustomerSpecialRepo) RequestSpecialPriceTx(ctx context.Context, quote customer.QuoteRow, impact *customer.MarginImpact, reason, expectedMargin string, operatorID int64, requestID string) (*customer.SpecialPriceResult, error) {
	now := time.Now().UTC()
	var res *customer.SpecialPriceResult
	err := r.txOf(ctx).Transaction(func(tx *gorm.DB) error {
		// 1. 干记得读一遍：update 要确保是当前 PENDING 状态期望（防并发双审批）。
		var cur quoteRowFull
		if err := tx.Table("customer_quote").
			Select("id", "special_price_status", "status").
			Where("id = ?", quote.ID).Take(&cur).Error; err != nil {
			return fmt.Errorf("reload quote %d: %w", quote.ID, err)
		}
		if cur.Status != customer.QuoteStatusDraft {
			return customer.ErrQuoteNotDraft
		}
		if cur.SpecialPriceStatus != nil && *cur.SpecialPriceStatus == customer.SpecialPricePending {
			return customer.ErrQuoteAlreadyPending
		}

		// 2. 设 special_price_status='PENDING'。
		if err := tx.Model(&quoteRowFull{}).Where("id = ?", quote.ID).
			Updates(map[string]any{
				"special_price_status": customer.SpecialPricePending,
				"updated_at":           now,
				"updated_by":           operatorID,
				"request_id":           requestID,
			}).Error; err != nil {
			return fmt.Errorf("update quote special_price_status=PENDING: %w", err)
		}

		// 3. change_request：sku_id=NULL / change_type=SPECIAL_PRICE / payload margin_impact。
		payload := map[string]any{
			"customer_quote_id": quote.ID,
			"current_price":     impact.CurrentPrice,
			"target_price":      impact.TargetPrice,
			"target_margin":     impact.TargetMargin,
			"reason":            reason,
			"expected_margin":   expectedMargin,
		}
		payloadJSON, _ := json.Marshal(payload)
		marginPreview, _ := json.Marshal(impact) // 冗余到 margin_preview（与 7b 的位置约定一致）
		crMap := map[string]any{
			"change_type":    customer.ChangeSpecialPrice,
			"sku_id":         nil,
			"risk_level":     "MID",
			"payload":        payloadJSON,
			"margin_preview": marginPreview,
			"status":         "PENDING",
			"created_by":     fmt.Sprintf("staff:%d", operatorID),
			"created_at":     now,
			"updated_at":     now,
			"request_id":     requestID,
		}
		if err := tx.Model(&changeRequestRow{}).Create(crMap).Error; err != nil {
			return fmt.Errorf("insert change_request: %w", err)
		}
		var crID int64
		if err := tx.Raw(`SELECT id FROM change_request WHERE request_id = ? ORDER BY id DESC LIMIT 1`, requestID).
			Row().Scan(&crID); err != nil {
			return fmt.Errorf("load change_request id: %w", err)
		}

		// 4. 2 步 approval_step（PRICING_OP → FINANCE，biz_type=change_type，裁决 7）。
		for i, role := range []string{"PRICING_OP", "FINANCE"} {
			step := approvalStepRow{
				BizType:      customer.ChangeSpecialPrice,
				BizID:        crID,
				StepNo:       i + 1,
				RequiredRole: role,
				CreatedAt:    now,
				UpdatedAt:    now,
				RequestID:    strPtr(requestID),
				CreatedBy:    int64Ptr(operatorID),
			}
			if err := tx.Create(&step).Error; err != nil {
				return fmt.Errorf("insert approval_step %d: %w", i+1, err)
			}
		}

		// 5. audit_log SPECIAL_PRICE_REQUEST（红线 10）。
		if err := r.audit.Record(db.WithDB(ctx, tx), AuditEntry{
			OperatorID: operatorID, OperatorRole: "STAFF",
			Action: "SPECIAL_PRICE_REQUEST", TargetType: "CUSTOMER_QUOTE", TargetID: quote.ID,
			SourceType: "HUMAN", RequestID: requestID,
			AfterValue: map[string]any{
				"quote_id":           quote.ID,
				"current_price":      impact.CurrentPrice,
				"current_margin":     impact.CurrentMargin,
				"target_price":       impact.TargetPrice,
				"target_margin":      impact.TargetMargin,
				"delta_gap_distance": impact.DeltaGapDistance,
				"reason":             reason,
				"expected_margin":    expectedMargin,
				"change_request_id":  crID,
			},
		}); err != nil {
			return fmt.Errorf("audit special_price_request: %w", err)
		}

		res = &customer.SpecialPriceResult{
			QuoteID:         quote.ID,
			ChangeRequestID: crID,
			StepCount:       2,
			Status:          customer.SpecialPricePending,
			MarginImpact:    impact,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

// ApplySpecialPriceApproved 审批全步通过后调用（main.go ApprovedHook 分发）。
// 单事务：customer_quote.special_price_status='APPROVED' + event_outbox('customer.special_price.approved') + audit。
// 不改 unit_price（价格是用户定的，审批只是"允许以这个价格报出去"的许可）。
func (r *CustomerSpecialRepo) ApplySpecialPriceApproved(ctx context.Context, changeRequestID int64, operatorID int64, requestID string) error {
	now := time.Now().UTC()
	return r.txOf(ctx).Transaction(func(tx *gorm.DB) error {
		// 1. 查 payload 拿 customer_quote_id。
		//    用 struct Take（与 ModelRepo.LoadChangePayload 同款）：
		//    GORM Scan(&[]byte) 对 jsonb 类型处理有 bug——
		//    会把 JSON 数据按 uint8 单字节解析报 "converting driver.Value type []uint8 to a uint8"。
		var cr struct {
			Payload []byte `gorm:"column:payload"`
		}
		if err := tx.Table("change_request").Where("id = ?", changeRequestID).
			Select("payload").Take(&cr).Error; err != nil {
			return fmt.Errorf("load payload cr=%d: %w", changeRequestID, err)
		}
		payloadRaw := cr.Payload
		if len(payloadRaw) == 0 {
			return fmt.Errorf("change_request %d payload 为空", changeRequestID)
		}
		var payload map[string]any
		if err := json.Unmarshal(payloadRaw, &payload); err != nil {
			return fmt.Errorf("parse payload: %w", err)
		}
		quoteIDRaw, ok := payload["customer_quote_id"].(float64)
		if !ok {
			return fmt.Errorf("change_request %d payload.customer_quote_id 缺失/类型错", changeRequestID)
		}
		quoteID := int64(quoteIDRaw)

		// 2. 改 quote。
		if err := tx.Model(&quoteRowFull{}).Where("id = ?", quoteID).
			Updates(map[string]any{
				"special_price_status": customer.SpecialPriceApproved,
				"updated_at":           now,
				"updated_by":           operatorID,
				"request_id":           requestID,
			}).Error; err != nil {
			return fmt.Errorf("update quote special_price_status=APPROVED: %w", err)
		}

		// 3. event_outbox。
		evPayload, _ := json.Marshal(map[string]any{
			"customer_quote_id": quoteID,
			"change_request_id": changeRequestID,
		})
		if err := tx.Create(&eventOutboxRow{
			EventType: "customer.special_price.approved", Payload: evPayload,
			Status: "PENDING", NextRunAt: now,
			CreatedAt: now, UpdatedAt: now,
			RequestID: strPtr(requestID), CreatedBy: int64Ptr(operatorID), UpdatedBy: int64Ptr(operatorID),
		}).Error; err != nil {
			return fmt.Errorf("enqueue customer.special_price.approved: %w", err)
		}

		// 4. audit。
		if err := r.audit.Record(db.WithDB(ctx, tx), AuditEntry{
			OperatorID: operatorID, OperatorRole: "STAFF",
			Action: "SPECIAL_PRICE_APPROVED", TargetType: "CUSTOMER_QUOTE", TargetID: quoteID,
			SourceType: "HUMAN", RequestID: requestID,
			AfterValue: map[string]any{
				"quote_id":             quoteID,
				"change_request_id":    changeRequestID,
				"special_price_status": customer.SpecialPriceApproved,
			},
		}); err != nil {
			return fmt.Errorf("audit special_price_approved: %w", err)
		}
		return nil
	})
}

// ------------------------------------------------------------
// 刷新：RefreshTx
// ------------------------------------------------------------

// RefreshTx 单事务：旧版本 EXPIRED + 新版本 INSERT（unit_price 保留、floor_price 新值）+ items + audit。
//
// 调用方已保证「不是 allSame」——至少一行的 floor_price 变了。
func (r *CustomerSpecialRepo) RefreshTx(ctx context.Context, old customer.QuoteRow, newItems []customer.QuoteItemDetail, changed []customer.RefreshChangedItem, reason string, operatorID int64, requestID string, now time.Time) (*customer.RefreshResult, error) {
	var result *customer.RefreshResult
	err := r.txOf(ctx).Transaction(func(tx *gorm.DB) error {
		// 1. MAX(version_no)+1 同客户内单调递增（与 9a GenerateQuoteTx 同口径）。
		var maxVer int
		if err := tx.Raw(`SELECT COALESCE(MAX(version_no),0) FROM customer_quote WHERE customer_id = ?`, old.CustomerID).
			Row().Scan(&maxVer); err != nil {
			return fmt.Errorf("max version_no: %w", err)
		}
		newVer := maxVer + 1

		// 2. 旧版本 EXPIRED。
		if err := tx.Model(&quoteRowFull{}).Where("id = ?", old.ID).
			Updates(map[string]any{
				"status":     customer.QuoteStatusExpired,
				"updated_at": now,
				"updated_by": operatorID,
				"request_id": requestID,
			}).Error; err != nil {
			return fmt.Errorf("expire old quote %d: %w", old.ID, err)
		}

		// 3. 新版本 INSERT。
		refreshDiff, _ := json.Marshal(map[string]any{
			"reason":         reason,
			"refreshed_at":   now,
			"changed_items":  changed,
			"old_version_no": old.VersionNo,
		})
		newRow := map[string]any{
			"customer_id":             old.CustomerID,
			"version_no":              newVer,
			"status":                  string(customer.QuoteStatusDraft),
			"need_refresh":            false,
			"refresh_diff":            refreshDiff,
			"special_price_status":    nil,                  // 新版本重新归零
			"valid_until":             old.ValidUntil,       // 沿用
			"price_book_version":      old.PriceBookVersion, // 沿用
			"owner_sales_operator_id": old.OwnerSalesID,
			"origin_owner_id":         nil,
			"quote_type":              old.QuoteType,
			"created_by":              operatorID,
			"created_at":              now,
			"updated_at":              now,
			"request_id":              requestID,
		}
		if err := tx.Table("customer_quote").Create(newRow).Error; err != nil {
			return fmt.Errorf("insert new quote version: %w", err)
		}
		var newID int64
		if err := tx.Raw(`SELECT id FROM customer_quote WHERE request_id = ? ORDER BY id DESC LIMIT 1`, requestID).
			Row().Scan(&newID); err != nil {
			return fmt.Errorf("load new quote id: %w", err)
		}

		// 4. 新版本 items。
		for _, it := range newItems {
			row2 := customerQuoteItemRow{
				CustomerQuoteID: newID,
				Currency:        it.Currency,
				UnitPrice:       it.UnitPrice.StringFixed(8),
				FloorPrice:      it.FloorPrice.StringFixed(8),
				CreatedAt:       now,
				UpdatedAt:       now,
				RequestID:       strPtr(requestID),
				CreatedBy:       int64Ptr(operatorID),
				UpdatedBy:       int64Ptr(operatorID),
			}
			if it.ResourceID > 0 {
				resourceID, priceItemKey := it.ResourceID, it.PriceItemKey
				row2.ResourceID = &resourceID
				row2.PriceItemKey = &priceItemKey
			} else {
				skuID := it.SKUID
				row2.SkuID = &skuID
			}
			if err := tx.Create(&row2).Error; err != nil {
				return fmt.Errorf("insert item sku=%d resource=%d: %w", it.SKUID, it.ResourceID, err)
			}
		}

		// 5. audit QUOTE_REFRESHED。
		if err := r.audit.Record(db.WithDB(ctx, tx), AuditEntry{
			OperatorID: operatorID, OperatorRole: "STAFF",
			Action: "QUOTE_REFRESHED", TargetType: "CUSTOMER_QUOTE", TargetID: old.ID,
			Reason: reason, SourceType: "HUMAN", RequestID: requestID,
			BeforeValue: map[string]any{
				"quote_id": old.ID, "version_no": old.VersionNo, "status": old.Status,
			},
			AfterValue: map[string]any{
				"quote_id": newID, "version_no": newVer, "status": customer.QuoteStatusDraft,
				"refresh_diff": string(refreshDiff),
			},
		}); err != nil {
			return fmt.Errorf("audit quote_refreshed: %w", err)
		}

		result = &customer.RefreshResult{
			QuoteID:      newID,
			OldVersionNo: old.VersionNo,
			NewVersionNo: newVer,
			ChangedItems: changed,
			Unchanged:    false,
			Status:       customer.QuoteStatusDraft,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
