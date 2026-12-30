// Package repo 的 customer_special.go：9b 特价审批 + 刷新 + 导出（SQL 读取与事务写入）。
//
// 红线：
//   - 不可变版本（红线 3）：customer_quote 刷新 = 同事务新版本 INSERT + 旧版本 EXPIRED。
//     禁止原地 UPDATE unit_price / floor_price。
//   - 事务边界（红线 8）：单事务内 DML + audit_log，跨表；事件出站用 event_outbox。
//   - 可见与可写（红线 7）：客户报价对全部内部角色可见（CheckQuoteOwnerScope 只判存在）；
//     写侧（导出 / 刷新 / 特价申请）由 service 在写库前调用 CheckQuoteWritable 收口，
//     口径为「主体责任人 / 当前办理人 / 领导 / 运营」。9a 时期的"后台接口无需 scope"
//     口径已被 docs/行级数据域过滤稽核报告-20261010.md §3.1 实测证伪（3 个 IDOR），见批次 2b。
package repo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"gorm.io/gorm/clause"

	"model_bss/internal/domain/customer"
	"model_bss/internal/domain/supply"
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

// ============================================================
// 可见 / 可写（红线 7：看全开、改按责任）
// ============================================================

// CheckQuoteOwnerScope 判某条 customer_quote 是否存在（读侧）。
//
// 2026-12-11 起语义只剩「存在」：客户报价对所有内部角色可见（"看全开"）。
// 写侧（导出 / 刷新 / 特价 / 提交审批）一律走 CheckQuoteWritable，别用这个方法。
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
	return true, true, nil
}

// CheckQuoteWritable 判「能不能改这份报价」（看全开、改按责任）。
//
// 口径同 CustomerRepo.CheckCustomerWritable：主体责任人 / 当前办理人 / 领导 / 运营。
// 报价的"当前办理人"取该客户进行中开通流程的启用节点办理人——审批通过后
// 派给运营、商务的办理人就是从这里进来的，与 f12 合同/授信的 authorizeSubjectOwner 一致。
func (r *CustomerSpecialRepo) CheckQuoteWritable(ctx context.Context, quoteID int64, scope customer.OwnerScope) (found bool, allowed bool, err error) {
	var ownerID sql.NullInt64
	var customerID int64
	if err := r.txOf(ctx).Raw(`SELECT owner_sales_operator_id, customer_id FROM customer_quote WHERE id = ?`, quoteID).
		Row().Scan(&ownerID, &customerID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, false, nil
		}
		return false, false, fmt.Errorf("load quote owner: %w", err)
	}
	if scope.CanWriteOwner(ownerID.Int64) {
		return true, true, nil
	}
	var handler bool
	if err := r.txOf(ctx).Raw(`SELECT EXISTS(
		SELECT 1 FROM onboarding_flow f
		  JOIN onboarding_node nd ON nd.flow_id = f.id
		 WHERE f.kind = 'CUSTOMER' AND f.owner_id = ? AND f.status = 'PROCESSING'
		   AND nd.enabled AND nd.assignee_id = ?)`, customerID, scope.StaffID).
		Row().Scan(&handler); err != nil {
		return true, false, fmt.Errorf("check quote handler: %w", err)
	}
	return true, handler, nil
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
	// QuoteNo 对外单号（需求 07）；草稿为空。
	QuoteNo string `gorm:"column:quote_no"`
	// ExportedSnapshotReady 这单有没有定稿快照（重下只读快照）。
	ExportedSnapshotReady bool `gorm:"column:exported_snapshot_ready"`
}

func (quoteRowFull) TableName() string { return "customer_quote" }

// LoadQuote 读一行。
func (r *CustomerSpecialRepo) LoadQuote(ctx context.Context, quoteID int64) (*customer.QuoteRow, error) {
	var row quoteRowFull
	if err := r.txOf(ctx).Table("customer_quote").
		Select("id", "customer_id", "version_no", "status", "quote_type",
			"special_price_status", "valid_until", "exported_at", "price_book_version",
			"owner_sales_operator_id", "origin_owner_id", "our_company",
			"COALESCE(quote_no, '') AS quote_no",
			"(exported_snapshot IS NOT NULL) AS exported_snapshot_ready").
		Where("id = ?", quoteID).
		Take(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, fmt.Errorf("load customer_quote %d: %w", quoteID, err)
	}
	return &customer.QuoteRow{
		ID:                    row.ID,
		CustomerID:            row.CustomerID,
		VersionNo:             row.VersionNo,
		Status:                row.Status,
		QuoteType:             row.QuoteType,
		SpecialPriceStatus:    row.SpecialPriceStatus,
		ValidUntil:            row.ValidUntil,
		ExportedAt:            row.ExportedAt,
		PriceBookVersion:      row.PriceBookVersion,
		OwnerSalesID:          row.OwnerSalesID,
		OurCompany:            row.OurCompany,
		QuoteNo:               row.QuoteNo,
		ExportedSnapshotReady: row.ExportedSnapshotReady,
	}, nil
}

// quoteItemDetailRow 是 customer_quote_item 的读侧。
// sku_id 自迁移 000048 起可空（资源口径明细 sku_id 为 NULL），故用 *int64。
type quoteItemDetailRow struct {
	SKUID           *int64  `gorm:"column:sku_id"`
	ResourceID      *int64  `gorm:"column:resource_id"`
	PriceItemKey    *string `gorm:"column:price_item_key"`
	StandardModelID int64   `gorm:"column:standard_model_id"`
	Currency        string  `gorm:"column:currency"`
	UnitPrice       string  `gorm:"column:unit_price"`
	FloorPrice      string  `gorm:"column:floor_price"`
	Region          string  `gorm:"column:region"`
	ModelName       string  `gorm:"column:model_name"`
	SupplierName    string  `gorm:"column:supplier_name"`
	OfficialAmount  string  `gorm:"column:official_amount"`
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
       COALESCE(sm.id, r.standard_model_id, 0) AS standard_model_id,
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
			StandardModelID: row.StandardModelID,
			Currency:        row.Currency,
			UnitPrice:       up,
			FloorPrice:      fp,
			Region:          row.Region,
			ModelName:       row.ModelName,
			SupplierName:    row.SupplierName,
			OfficialAmount:  row.OfficialAmount,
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
		Country   string
		TaxRate   string
		OwnerName string
	}
	err := r.txOf(ctx).Table("customer_profile AS cp").
		Select("COALESCE(ls.legal_name,'') AS legal_name,COALESCE(cp.registration_country,'') AS country, COALESCE(cp.tax_rate::text,'') AS tax_rate, COALESCE(st.name,'') AS owner_name").
		Joins("LEFT JOIN legal_subject ls ON ls.id = cp.subject_id").
		Joins("LEFT JOIN internal_staff st ON st.id = ?", ownerSalesID).
		Where("cp.id = ?", customerID).
		Scan(&row).Error
	if err != nil {
		return customer.QuoteHeaderInfo{}, fmt.Errorf("load quote header %d: %w", customerID, err)
	}
	if row.TaxRate == "" {
		if rate := supply.DefaultTaxRateForCountry(row.Country); rate != nil {
			row.TaxRate = *rate
		}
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

		// 4. 2 步 approval_step（OPS → FINANCE，biz_type=change_type，裁决 7）。
		for i, role := range []string{"OPS", "FINANCE"} {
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

// ------------------------------------------------------------------
// 需求 07：独立报价单（单号 / 定稿快照 / 成单）
// ------------------------------------------------------------------

// NextQuoteSeqForDay 取「该单号日期」已用的最大流水号（**全局**，不按客户）。
//
// 为什么是全局：单号 CQ-YYYYMMDD-NNNN 是公司当日第 N 张报价单，
// uk_cq_no 也是 **全表唯一**（`UNIQUE(quote_no) WHERE quote_no <> ”`）。
// 2026-12-21 实测踩到：原先 WHERE 多了 customer_id，两个不同客户同一天导出
// 各自算出 0001 → 第二个必然撞 uk_cq_no（不是并发，是必然而撞）。
// 期望口径见 design 07 §3.2「当日流水」，没提按客户分组。
//
// 单号形如 CQ-20261218-0001，流水部分用正则取出最大值。
// 不用 count(*)+1：删过单之后会重号；也不用 MAX(quote_no) 直接字符串比：
// 流水超过 4 位时（10000）字符串序会把 "9999" 排在 "10000" 之后。
func (r *CustomerSpecialRepo) NextQuoteSeqForDay(ctx context.Context, day string) (int, error) {
	var maxSeq *int
	err := r.txOf(ctx).Raw(`
SELECT MAX((regexp_match(quote_no, '^CQ-[0-9]{8}-([0-9]+)$'))[1]::int) AS seq
  FROM customer_quote
 WHERE quote_no LIKE ?`, "CQ-"+day+"-%").Scan(&maxSeq).Error
	if err != nil {
		return 0, fmt.Errorf("max quote seq day=%s: %w", day, err)
	}
	if maxSeq == nil {
		return 0, nil
	}
	return *maxSeq, nil
}

// CreateExportedQuote 把草稿复制成一张正式单（单事务）。
//
// 为什么是「复制」而不是「改原行」：需求 07 要求每张正式单内容不可变，
// 复制一份能让草稿继续被改、被再次导出，得到互不影响的 CQ-...-0001 / -0002。
//
// 并发：单号撞 uk_cq_no → 23505 → 翻译成 ErrQuoteNoConflict（上层 409），**不自动重试**。
// 这与 GenerateQuoteTx 的既有口径一致：自动重试会掩盖真并发 bug。
func (r *CustomerSpecialRepo) CreateExportedQuote(ctx context.Context, in customer.CreateExportedQuoteInput) (*customer.CreatedExportedQuote, error) {
	if in.SourceQuoteID <= 0 || in.CustomerID <= 0 || in.QuoteNo == "" || in.OperatorID <= 0 {
		return nil, customer.ErrQuoteForExportNotFound
	}
	at := in.At
	if at.IsZero() {
		at = time.Now().UTC()
	}
	var created *customer.CreatedExportedQuote
	err := r.txOf(ctx).Transaction(func(tx *gorm.DB) error {
		tx = tx.WithContext(ctx)
		// 锁住源草稿：防同一个人双击导出时两次都读到 DRAFT 各自建单（那是允许的，
		// 但要在同一把锁下串行，才能保证单号流水不互相插队）。
		var source quoteRowFull
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", in.SourceQuoteID).Take(&source).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return customer.ErrQuoteForExportNotFound
			}
			return fmt.Errorf("lock source quote %d: %w", in.SourceQuoteID, err)
		}
		if strings.EqualFold(source.Status, customer.QuoteStatusFormal) {
			return customer.ErrQuoteAlreadyExported
		}
		row := map[string]any{
			"customer_id":             in.CustomerID,
			"version_no":              1, // 需求 07：不再递增，历史字段
			"status":                  customer.QuoteStatusFormal,
			"need_refresh":            false,
			"valid_until":             source.ValidUntil,
			"price_book_version":      source.PriceBookVersion,
			"owner_sales_operator_id": source.OwnerSalesID,
			"origin_owner_id":         source.OriginOwnerID,
			"created_by":              in.OperatorID,
			"created_at":              at,
			"updated_at":              at,
			"updated_by":              in.OperatorID,
			"quote_type":              source.QuoteType,
			"our_company":             source.OurCompany,
			"quote_no":                in.QuoteNo,
			"exported_at":             at,
			"exported_by":             in.OperatorID,
			"snapshot":                gorm.Expr("(SELECT snapshot FROM customer_quote WHERE id = ?)", in.SourceQuoteID),
			"exported_snapshot":       gorm.Expr("?::jsonb", string(in.Snapshot)),
		}
		if in.RequestID != "" {
			row["request_id"] = in.RequestID
		}
		if err := tx.Table("customer_quote").Create(row).Error; err != nil {
			// 单号撞唯一索引：23505。注意必须按**新索引名**识别（旧代码认的是 uk_cq_ver）。
			if isQuoteNoConflict(err) {
				return customer.ErrQuoteNoConflict
			}
			return fmt.Errorf("insert exported quote: %w", err)
		}
		var newID int64
		if err := tx.Table("customer_quote").
			Select("id").Where("quote_no = ?", in.QuoteNo).Order("id DESC").Limit(1).Scan(&newID).Error; err != nil || newID == 0 {
			return fmt.Errorf("load exported quote id: %w", err)
		}
		// 复制明细：数值原样搬，不重算（单价/底价/系数都是报价时的口径）。
		if err := tx.Exec(`
INSERT INTO customer_quote_item (customer_quote_id, sku_id, resource_id, price_item_key, currency,
                                 unit_price, floor_price, quotation_coefficient, pricing_mode, amount_input,
                                 created_at, updated_at, request_id, created_by, updated_by)
SELECT ?, sku_id, resource_id, price_item_key, currency,
       unit_price, floor_price, quotation_coefficient, pricing_mode, amount_input,
       ?, ?, NULLIF(?, ''), ?, ?
  FROM customer_quote_item WHERE customer_quote_id = ?`,
			newID, at, at, in.RequestID, in.OperatorID, in.OperatorID, in.SourceQuoteID).Error; err != nil {
			return fmt.Errorf("copy quote items: %w", err)
		}
		if err := r.audit.Record(db.WithDB(ctx, tx), AuditEntry{
			OperatorID: in.OperatorID, OperatorRole: "STAFF",
			Action: "QUOTE_EXPORTED", TargetType: "CUSTOMER_QUOTE", TargetID: newID,
			SourceType: "HUMAN", RequestID: in.RequestID,
			AfterValue: map[string]any{
				"quote_no": in.QuoteNo, "source_quote_id": in.SourceQuoteID,
				"exported_at": at.Format(time.RFC3339),
			},
		}); err != nil {
			return fmt.Errorf("audit quote export: %w", err)
		}
		// 导出专用的中间草稿只在成单成功后隐藏，失败时保留，便于恢复。
		if err := tx.Exec(`UPDATE customer_quote SET snapshot=jsonb_set(snapshot,'{exported_as}',to_jsonb(?::bigint))
 WHERE id=? AND status='DRAFT' AND snapshot->>'export_source'='true'`, newID, in.SourceQuoteID).Error; err != nil {
			return fmt.Errorf("mark export source: %w", err)
		}
		created = &customer.CreatedExportedQuote{QuoteID: newID, QuoteNo: in.QuoteNo, ExportedAt: at}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return created, nil
}

// 只比对同一正式单自己的销售明细，不用当前供应价格重算旧单。
func quoteSnapshotConflict(tx *gorm.DB, quoteID int64) (bool, error) {
	var conflict bool
	err := tx.Raw(`SELECT EXISTS (
 SELECT FROM customer_quote q
 WHERE q.id=? AND q.exported_snapshot IS NOT NULL AND (
 q.exported_snapshot->>'quote_no' <> q.quote_no OR
 q.exported_snapshot->>'customer_id' <> q.customer_id::text OR EXISTS (
 SELECT FROM jsonb_array_elements(q.exported_snapshot->'lines') AS line
 CROSS JOIN LATERAL jsonb_array_elements(line->'price_items') AS price
 JOIN customer_quote_item i ON i.customer_quote_id=q.id AND i.resource_id::text=line->>'resource_id'
   AND i.price_item_key=price->>'price_item_key'
 WHERE price->>'currency' IS DISTINCT FROM i.currency OR
   i.unit_price IS DISTINCT FROM CASE WHEN price->>'unit_price' ~ '^[0-9]+([.][0-9]+)?$' THEN (price->>'unit_price')::numeric END
   OR (i.quotation_coefficient IS NOT NULL AND i.quotation_coefficient IS DISTINCT FROM CASE WHEN line->>'quotation_coefficient' ~ '^[0-9]+([.][0-9]+)?$' THEN (line->>'quotation_coefficient')::numeric END)
 )))`, quoteID).Row().Scan(&conflict)
	return conflict, err
}

// LoadExportedSnapshot 读定稿快照（没有则返回 nil，不报错）。
func (r *CustomerSpecialRepo) LoadExportedSnapshot(ctx context.Context, quoteID int64) ([]byte, error) {
	var raw []byte
	err := r.txOf(ctx).Raw(`SELECT exported_snapshot FROM customer_quote WHERE id = ?`, quoteID).Row().Scan(&raw)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("load exported snapshot %d: %w", quoteID, err)
	}
	if len(raw) > 0 {
		if conflict, err := quoteSnapshotConflict(r.txOf(ctx), quoteID); err != nil {
			return nil, err
		} else if conflict {
			return nil, customer.ErrQuoteApprovalEvidence
		}
	}
	return raw, nil
}

// isQuoteNoConflict 判断是不是撞了 uk_cq_no（unique_violation on quote_no）。
//
// 按约束名判断而不是只认 23505：本表还有主键等其它唯一约束，
// 一律当"单号重复"会把真正的 bug 说成"重试一下"。
func isQuoteNoConflict(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	if !strings.Contains(msg, "23505") && !strings.Contains(msg, "duplicate key") {
		return false
	}
	return strings.Contains(msg, "uk_cq_no") || strings.Contains(msg, "quote_no")
}
