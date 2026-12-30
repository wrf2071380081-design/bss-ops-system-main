// Package repo 的 customer_quote_approval.go：客户报价单审批（000057）。
//
// 方法挂在 CustomerSpecialRepo 上：它已经有 txOf / applyQuoteOwnerScope / CheckQuoteOwnerScope
// 与 audit，再开一个 repo 结构只会多一份一模一样的数据域代码。
//
// 红线：
//   - 写路径单事务（红线 8）：审批单 + 逐模型行 + customer_quote.status + audit_log 同一事务。
//   - 并发（红线 6 的乐观锁变体）：审批单与报价单都先 SELECT ... FOR UPDATE，
//     避免两个人同时批准把同一行改两次；逐模型 UPDATE 再带 result='PENDING' 条件兜底。
//   - 幂等（红线 5）：API 层挂 Idempotency，这里只管事务内的状态机。
package repo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"model_bss/internal/domain/customer"
)

// quoteApprovalRowFull 是 customer_quote_approval 的读侧。
type quoteApprovalRowFull struct {
	ID                 int64      `gorm:"column:id"`
	QuoteID            int64      `gorm:"column:customer_quote_id"`
	Status             string     `gorm:"column:status"`
	ModelCount         int        `gorm:"column:model_count"`
	Note               *string    `gorm:"column:note"`
	SubmittedBy        int64      `gorm:"column:submitted_by"`
	SubmittedAt        time.Time  `gorm:"column:submitted_at"`
	DecidedBy          *int64     `gorm:"column:decided_by"`
	DecidedAt          *time.Time `gorm:"column:decided_at"`
	OpsAssigneeID      *int64     `gorm:"column:ops_assignee_id"`
	BusinessAssigneeID *int64     `gorm:"column:business_assignee_id"`
	WithdrawnReason    *string    `gorm:"column:withdrawn_reason"`
}

func (quoteApprovalRowFull) TableName() string { return "customer_quote_approval" }

// quoteApprovalItemRow 是 customer_quote_approval_row 的读侧。
type quoteApprovalItemRow struct {
	ID              int64      `gorm:"column:id"`
	ApprovalID      int64      `gorm:"column:approval_id"`
	StandardModelID int64      `gorm:"column:standard_model_id"`
	ModelName       string     `gorm:"column:model_name"`
	OfficialID      string     `gorm:"column:official_id"`
	ItemCount       int        `gorm:"column:item_count"`
	PriceMin        *string    `gorm:"column:price_min"`
	PriceMax        *string    `gorm:"column:price_max"`
	Result          string     `gorm:"column:result"`
	Reason          *string    `gorm:"column:reason"`
	DecidedBy       *int64     `gorm:"column:decided_by"`
	DecidedAt       *time.Time `gorm:"column:decided_at"`
	PriceDetail     []byte     `gorm:"column:price_detail"`
}

func (quoteApprovalItemRow) TableName() string { return "customer_quote_approval_row" }

// quoteModelGroup 是按标准模型聚合的待审批行。
type quoteModelGroup struct {
	StandardModelID int64   `gorm:"column:standard_model_id"`
	ModelName       string  `gorm:"column:model_name"`
	OfficialID      string  `gorm:"column:official_id"`
	ItemCount       int     `gorm:"column:item_count"`
	PriceMin        *string `gorm:"column:price_min"`
	PriceMax        *string `gorm:"column:price_max"`
	// PriceDetail 是该模型下各价项的单价快照（jsonb 文本），落审批行，
	// 让审批详情能像原型那样直接把「输入 / 输出 / 缓存」的价目摆出来。
	PriceDetail *string `gorm:"column:price_detail"`
}

// quoteModelGroupQuery 是「报价单明细 → 按标准模型聚合」的唯一口径。
//
// 只用定稿单的明细与定价依据。当前产品库只核实资源的模型及平台身份。
const quoteModelGroupQuery = `
 SELECT r.standard_model_id, frozen.line->>'model_name' AS model_name,
        COALESCE(frozen.line->>'official_id',sm.official_id,'') AS official_id,
        count(*) AS item_count, min(i.unit_price)::text AS price_min, max(i.unit_price)::text AS price_max,
        jsonb_agg(jsonb_build_object('key',i.price_item_key,'price',i.unit_price::text,'currency',i.currency,
            'coefficient',i.quotation_coefficient::text,'amount',basis.item->>'amount',
            'unit_code',basis.item->>'unit_code','unit_quantity',basis.item->>'unit_quantity',
            'label',basis.item->>'label','condition',basis.item->>'condition')
            ORDER BY i.price_item_key)::text AS price_detail
 FROM customer_quote_item i JOIN customer_quote q ON q.id=i.customer_quote_id
 JOIN resource r ON r.id=i.resource_id LEFT JOIN standard_model sm ON sm.id=r.standard_model_id
 CROSS JOIN LATERAL (SELECT q.snapshot->'pricing_basis'->(i.resource_id::text||':'||i.price_item_key) AS item) basis
 JOIN LATERAL jsonb_array_elements(q.exported_snapshot->'lines') frozen(line)
   ON frozen.line->>'resource_id'=r.id::text AND frozen.line->>'standard_model_id'=r.standard_model_id::text
 WHERE q.id=? GROUP BY 1,2,3 ORDER BY 3,1`

// 缺少或冲突的证据只影响相应模型。校验在查看和送审时共用，禁止只靠前端禁用。
func invalidQuoteModels(tx *gorm.DB, quoteID int64) (map[int64]bool, error) {
	var ids []int64
	err := tx.Raw(`WITH frozen AS (
 SELECT q.id, q.customer_id, q.quote_no, q.exported_snapshot snap, q.snapshot, x.line,
  count(*) OVER (PARTITION BY x.line->>'standard_model_id') AS copies
 FROM customer_quote q CROSS JOIN LATERAL jsonb_array_elements(q.exported_snapshot->'lines') x(line)
 WHERE q.id=?)
 SELECT DISTINCT r.standard_model_id FROM frozen f
 JOIN resource r ON r.id::text=f.line->>'resource_id'
 JOIN customer_quote_item i ON i.customer_quote_id=f.id AND i.resource_id=r.id
 CROSS JOIN LATERAL (SELECT f.snapshot->'pricing_basis'->(r.id::text||':'||i.price_item_key) item) b
 WHERE (f.copies=1 AND f.snap->>'customer_id'=f.customer_id::text AND f.snap->>'quote_no'=f.quote_no
 AND f.line->>'standard_model_id'=r.standard_model_id::text AND f.line->>'region'=r.region
 AND b.item->>'currency'=i.currency AND b.item->>'region'=r.region
 AND b.item->>'unit_code'<>'' AND b.item->>'unit_quantity'<>''
 AND i.quotation_coefficient>0 AND i.quotation_coefficient=CASE WHEN f.line->>'quotation_coefficient' ~ '^[0-9]+([.][0-9]+)?$' THEN (f.line->>'quotation_coefficient')::numeric END
 AND jsonb_array_length(f.line->'price_items')=(SELECT count(*) FROM customer_quote_item ci WHERE ci.customer_quote_id=f.id AND ci.resource_id=r.id)
 AND EXISTS (SELECT 1 FROM jsonb_array_elements(f.line->'price_items') p WHERE p->>'price_item_key'=i.price_item_key
    AND p->>'currency'=i.currency AND p->>'official_price'=b.item->>'amount' AND p->>'official_price'<>''
    AND p->>'quotation_coefficient'=f.line->>'quotation_coefficient'
    AND i.unit_price=CASE WHEN p->>'unit_price' ~ '^[0-9]+([.][0-9]+)?$' THEN (p->>'unit_price')::numeric END)) IS NOT TRUE`, quoteID).Scan(&ids).Error
	bad := make(map[int64]bool, len(ids))
	for _, id := range ids {
		bad[id] = true
	}
	return bad, err
}

// GroupQuoteItemsByModel 把一张报价单的明细按标准模型聚合（提交审批时的行来源）。
//
// 口径：一个模型可能有 text_input / text_output 多个价项，审批看的是「模型能不能卖」，
// 所以行粒度是模型，价项只留数量与价格区间。SKU 口径的老明细 join 不出标准模型，
// standard_model_id 落 0，模型名用 sku 的展示名兜底（不编造标准模型 ID）。
func (r *CustomerSpecialRepo) GroupQuoteItemsByModel(ctx context.Context, quoteID int64) ([]quoteModelGroup, error) {
	var rows []quoteModelGroup
	if err := r.txOf(ctx).Raw(quoteModelGroupQuery, quoteID).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("group quote items: %w", err)
	}
	return rows, nil
}

// LatestExportedQuoteID 读该客户最近一张已导出报价（客户模型开通申请挂在它上面）。
//
// 口径与「接入模型」候选一致：exported_at 非空才算定稿（2026-12-07 报价去审批后，
// status 恒为 DRAFT，不能再用 status 判）。
func (r *CustomerSpecialRepo) LatestExportedQuoteID(ctx context.Context, customerID int64) (int64, error) {
	var id int64
	err := r.base.WithContext(ctx).Table("customer_quote").
		Select("id").
		Where("customer_id = ? AND exported_at IS NOT NULL", customerID).
		Order("exported_at DESC, id DESC").
		Limit(1).
		Scan(&id).Error
	if err != nil {
		return 0, fmt.Errorf("latest exported quote: %w", err)
	}
	return id, nil
}

// 只拦截仍在审批、办理中的模型，以及本单曾经生效过的模型。
// 调价会更新绑定上的 quote_id，因此还要查历史 OPENED 明细，避免旧单重新生效。
// 正式单查看和提交共用这个范围，提交端还需在客户锁内复查。
func busyQuoteModels(tx *gorm.DB, customerID, quoteID int64) (map[int64]bool, error) {
	var ids []int64
	if err := tx.Raw(`
 SELECT ar.standard_model_id FROM customer_quote_approval_row ar
 JOIN customer_quote_approval a ON a.id=ar.approval_id
 JOIN customer_quote q ON q.id=a.customer_quote_id
 WHERE q.customer_id=? AND a.status='PENDING' AND ar.result='PENDING'
 UNION
 SELECT m.standard_model_id FROM customer_onboarding_model m
 JOIN onboarding_flow f ON f.id=m.flow_id
 WHERE f.kind='CUSTOMER' AND f.owner_id=?
   AND ((f.status='PROCESSING' AND m.status='PENDING') OR (f.customer_quote_id=? AND m.status='OPENED'))
 UNION
 SELECT standard_model_id FROM customer_resource_link
 WHERE customer_profile_id=? AND quote_id=? AND NOT archived AND state IN ('ACTIVE','DISABLED')`, customerID, customerID, quoteID, customerID, quoteID).Scan(&ids).Error; err != nil {
		return nil, err
	}
	busy := make(map[int64]bool, len(ids))
	for _, id := range ids {
		busy[id] = true
	}
	return busy, nil
}

// SubmitQuoteApprovalTx 根据客户确认的正式报价单，生成逐模型待决行。
func (r *CustomerSpecialRepo) SubmitQuoteApprovalTx(ctx context.Context, quoteID, previousApprovalID int64, modelIDs []int64, operatorID int64, requestID string) (*customer.QuoteApproval, error) {
	var result *customer.QuoteApproval
	err := r.base.Transaction(func(tx *gorm.DB) error {
		tx = tx.WithContext(ctx)
		var isApprover bool
		if err := tx.Raw("SELECT COALESCE(can_approve_customer_quote,false) FROM internal_staff WHERE id=?", operatorID).Row().Scan(&isApprover); err != nil {
			return err
		}
		if isApprover {
			return customer.ErrQuoteApprovalSubmitter
		}
		var quote quoteRowFull
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", quoteID).Take(&quote).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return customer.ErrQuoteNotFound
			}
			return fmt.Errorf("lock quote %d: %w", quoteID, err)
		}
		// 需求 07：审批引用的是**已定稿的正式单**（status=FORMAL）。
		// 之前判 DRAFT 是因为"导出"只打 exported_at、状态仍是 DRAFT；
		// 现在导出会生成独立 FORMAL 单，所以这里必须认 FORMAL。
		// 兼容：迁移前导出的老单可能还是 DRAFT 但已有 exported_at，一并放行。
		isFormal := strings.EqualFold(quote.Status, customer.QuoteStatusFormal)
		if !isFormal && quote.ExportedAt == nil {
			return customer.ErrQuoteApprovalQuoteStatus
		}
		if len(modelIDs) == 0 {
			return customer.ErrQuoteApprovalNoModels
		}
		seen := make(map[int64]bool, len(modelIDs))
		for _, id := range modelIDs {
			if id <= 0 || seen[id] {
				return customer.ErrQuoteApprovalModelNotInQuote
			}
			seen[id] = true
		}
		groups, err := r.groupWithTx(ctx, tx, quoteID)
		if err != nil {
			return err
		}
		if len(groups) == 0 {
			return customer.ErrQuoteApprovalNoModels
		}
		// 关联重报：只把上一张审批里被驳回的模型纳入本次审批。
		if previousApprovalID > 0 {
			groups, err = r.reapplyGroups(tx, quoteID, previousApprovalID, modelIDs, groups)
			if err != nil {
				return err
			}
		} else if len(modelIDs) > 0 {
			// 2026-12-07（恢复客户模型开通审批）：首次提交也允许只申请指定模型。
			// 语义从「报价审批」变成「客户模型开通申请」——申请人勾哪几个，就只批哪几个；
			// 不在报价里的模型必须报错，不能静默忽略（否则界面勾了等于没勾）。
			groups, err = r.filterGroups(tx, quoteID, modelIDs, groups)
			if err != nil {
				return err
			}
		}
		// 不同正式单的行锁互不冲突，所以按客户串行校验。只检查本次勾选的模型。
		var locked int64
		if err := tx.Raw("SELECT id FROM customer_profile WHERE id=? FOR UPDATE", quote.CustomerID).Row().Scan(&locked); err != nil {
			return err
		}
		bad, err := invalidQuoteModels(tx, quoteID)
		if err != nil {
			return err
		}
		for _, id := range modelIDs {
			if bad[id] {
				return customer.ErrQuoteApprovalEvidence
			}
		}
		busy, err := busyQuoteModels(tx, locked, quoteID)
		if err != nil {
			return err
		}
		for _, group := range groups {
			if busy[group.StandardModelID] {
				return fmt.Errorf("%w：%s", customer.ErrQuoteApprovalOnboardingBusy, group.ModelName)
			}
		}
		var kinds int64
		if err := tx.Raw(`SELECT count(DISTINCT EXISTS (
           SELECT 1 FROM customer_resource_link l LEFT JOIN resource old ON old.id=l.resource_id LEFT JOIN customer_quote active_quote ON active_quote.id=l.quote_id AND active_quote.customer_id=l.customer_profile_id
           WHERE l.customer_profile_id=? AND NOT l.archived AND l.state IN ('ACTIVE','DISABLED')
           AND l.standard_model_id=src.standard_model_id AND COALESCE(old.region,active_quote.exported_snapshot->'lines'->0->>'region')=src.region))
           FROM customer_quote_item qi JOIN resource src ON src.id=qi.resource_id
           WHERE qi.customer_quote_id=? AND src.standard_model_id IN ?`, locked, quoteID, modelIDs).Row().Scan(&kinds); err != nil {
			return err
		}
		if kinds > 1 {
			return customer.ErrQuoteApprovalMixed
		}
		now := time.Now()
		// 需求 07：审批引用"具体单号"，不再用「#id V2」这种版本说法。
		label := fmt.Sprintf("#%d", quoteID)
		if quote.QuoteNo != "" {
			label = quote.QuoteNo
		}
		note := fmt.Sprintf("报价单 %s 提交审批", label)
		var previous any
		if previousApprovalID > 0 {
			previous = previousApprovalID
			note = fmt.Sprintf("报价单 %s 关联驳回模型重报（来源审批 #%d）", label, previousApprovalID)
		}
		if err := tx.Table("customer_quote_approval").Create(map[string]any{
			"customer_quote_id":    quoteID,
			"status":               customer.QuoteApprovalPending,
			"model_count":          len(groups),
			"note":                 note,
			"submitted_by":         operatorID,
			"submitted_at":         now,
			"request_id":           requestID,
			"created_at":           now,
			"updated_at":           now,
			"previous_approval_id": previous,
		}).Error; err != nil {
			return fmt.Errorf("insert approval: %w", err)
		}
		var approvalID int64
		if err := tx.Table("customer_quote_approval").
			Select("id").Where("customer_quote_id = ? AND status = ? AND request_id = ?",
			quoteID, customer.QuoteApprovalPending, requestID).
			Order("id DESC").Limit(1).Scan(&approvalID).Error; err != nil || approvalID == 0 {
			return fmt.Errorf("load inserted approval id: %w", err)
		}
		for i, group := range groups {
			if err := tx.Table("customer_quote_approval_row").Create(map[string]any{
				"approval_id":       approvalID,
				"standard_model_id": group.StandardModelID,
				"model_name":        group.ModelName,
				"official_id":       group.OfficialID,
				"item_count":        group.ItemCount,
				"price_min":         group.PriceMin,
				"price_max":         group.PriceMax,
				"price_detail":      gorm.Expr("?::jsonb", group.PriceDetail),
				"result":            customer.ApprovalRowPending,
				"sort_no":           i + 1,
			}).Error; err != nil {
				return fmt.Errorf("insert approval row %d: %w", i+1, err)
			}
		}
		// 2026-12-07：不再把报价单改成 PENDING。
		// 报价已按「导出即定稿」处理（定稿判据是 exported_at），审批的对象是**开通申请**，
		// 不是报价本身；改报价状态会把语义又拉回「报价要审批」的老路。
		if err := r.audit.Record(ctx, AuditEntry{
			OperatorID: operatorID, OperatorRole: "STAFF",
			Action: "QUOTE_SUBMIT_APPROVAL", TargetType: "CUSTOMER_QUOTE", TargetID: quoteID,
			SourceType: "HUMAN", RequestID: requestID,
			AfterValue: map[string]any{
				"approval_id": approvalID, "model_count": len(groups),
				"models": approvalModelNames(groups),
			},
		}); err != nil {
			return fmt.Errorf("audit quote submit: %w", err)
		}
		result = &customer.QuoteApproval{ID: approvalID, QuoteID: quoteID, Status: customer.QuoteApprovalPending}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return r.LoadQuoteApproval(ctx, result.ID)
}

// filterGroups 把「本次申请」收窄到调用方勾选的模型。
//
// 与 reapplyGroups 的区别：这里不查上一张审批，只要求勾选模型**确实在这张报价里**
// （客户模型开通申请的语义）。请求里出现报价外的模型一律报错，不静默忽略——
// 静默忽略会让操作人以为「勾上了」，实际没进审批。
func (r *CustomerSpecialRepo) filterGroups(tx *gorm.DB, quoteID int64, modelIDs []int64, groups []quoteModelGroup) ([]quoteModelGroup, error) {
	wanted := make(map[int64]bool, len(modelIDs))
	for _, id := range modelIDs {
		if id > 0 {
			wanted[id] = true
		}
	}
	if len(wanted) == 0 {
		return nil, customer.ErrQuoteApprovalNoModels
	}
	out := make([]quoteModelGroup, 0, len(wanted))
	seen := make(map[int64]bool, len(groups))
	for _, group := range groups {
		seen[group.StandardModelID] = true
		if wanted[group.StandardModelID] {
			out = append(out, group)
		}
	}
	for id := range wanted {
		if !seen[id] {
			return nil, customer.ErrQuoteApprovalModelNotInQuote
		}
	}
	if len(out) == 0 {
		return nil, customer.ErrQuoteApprovalNoModels
	}
	_ = quoteID
	return out, nil
}

// reapplyGroups 校验并收窄「关联驳回模型重报」的范围。
//
// 规则（对齐原型「关联驳回模型新申请」）：
//  1. 来源审批必须已经结束，且结论是部分批准或已驳回；
//  2. 来源审批属于同一个客户；
//  3. 本次要审的模型必须都在来源审批的**驳回**行里（不能用重报去夹带已批准的模型，
//     否则已批准的模型会重复进审批、重复派待办）；
//  4. 这些模型在本次新报价单里必须真的有价目行。
func (r *CustomerSpecialRepo) reapplyGroups(tx *gorm.DB, quoteID, previousApprovalID int64, modelIDs []int64, groups []quoteModelGroup) ([]quoteModelGroup, error) {
	var prev struct {
		ID         int64  `gorm:"column:id"`
		Status     string `gorm:"column:status"`
		CustomerID int64  `gorm:"column:customer_id"`
	}
	if err := tx.Table("customer_quote_approval a").
		Select("a.id, a.status, q.customer_id").
		Joins("JOIN customer_quote q ON q.id = a.customer_quote_id").
		Where("a.id = ?", previousApprovalID).
		Take(&prev).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, customer.ErrQuoteApprovalNotFound
		}
		return nil, fmt.Errorf("load previous approval %d: %w", previousApprovalID, err)
	}
	if prev.Status != customer.QuoteApprovalPartial && prev.Status != customer.QuoteApprovalRejected {
		return nil, customer.ErrQuoteApprovalReapplyStatus
	}
	var currentCustomer int64
	if err := tx.Table("customer_quote").Select("customer_id").Where("id = ?", quoteID).Scan(&currentCustomer).Error; err != nil {
		return nil, fmt.Errorf("load quote customer: %w", err)
	}
	if currentCustomer != prev.CustomerID {
		return nil, customer.ErrQuoteApprovalReapplyOther
	}
	var rejected []int64
	if err := tx.Table("customer_quote_approval_row").
		Where("approval_id = ? AND result = ? AND standard_model_id > 0", previousApprovalID, customer.ApprovalRowRejected).
		Pluck("standard_model_id", &rejected).Error; err != nil {
		return nil, fmt.Errorf("load previous rejected rows: %w", err)
	}
	allowed := make(map[int64]bool, len(rejected))
	for _, id := range rejected {
		allowed[id] = true
	}
	// 没显式指定模型范围时，默认就是「上一轮被驳回的全部模型」——
	// 前端手里没有标准模型 id，让它传只会逼出一个错口径。
	wanted := make(map[int64]bool, len(modelIDs))
	if len(modelIDs) == 0 {
		for _, id := range rejected {
			wanted[id] = true
		}
	} else {
		for _, id := range modelIDs {
			if !allowed[id] {
				return nil, customer.ErrQuoteApprovalReapplyScope
			}
			wanted[id] = true
		}
	}
	if len(wanted) == 0 {
		return nil, customer.ErrQuoteApprovalReapplyModel
	}
	out := make([]quoteModelGroup, 0, len(groups))
	for _, group := range groups {
		if wanted[group.StandardModelID] {
			out = append(out, group)
		}
	}
	if len(out) == 0 {
		// 新报价单里没有任何一个被驳回的模型：要么没配来源，要么模型口径对不上。
		return nil, customer.ErrQuoteApprovalReapplyNoRows
	}
	return out, nil
}

// groupWithTx 是 GroupQuoteItemsByModel 的事务内版本（提交审批时用同一个 tx 读）。
func (r *CustomerSpecialRepo) groupWithTx(ctx context.Context, tx *gorm.DB, quoteID int64) ([]quoteModelGroup, error) {
	var rows []quoteModelGroup
	if err := tx.WithContext(ctx).Raw(quoteModelGroupQuery, quoteID).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("group quote items: %w", err)
	}
	return rows, nil
}

func approvalModelNames(groups []quoteModelGroup) []string {
	names := make([]string, 0, len(groups))
	for _, group := range groups {
		names = append(names, group.ModelName)
	}
	return names
}

// DecideQuoteApprovalTx 逐模型批准/驳回（对齐原型的三分法）：
//
//	全部批准 → 审批单 APPROVED（=原型「已分派」）、报价单 APPROVED
//	部分批准 → 审批单 PARTIAL（原型「部分批准」）、报价单 PARTIAL
//	全部驳回 → 审批单 REJECTED、报价单回 DRAFT（改价后可重提）
//
// 只要有批准模型，就在**同一事务**里给技术/商务办理人各派一条待办——
// 原型是「提交结论的瞬间就派活」，不是批完再让人手工发起。
func (r *CustomerSpecialRepo) DecideQuoteApprovalTx(ctx context.Context, approvalID int64, in customer.DecideRecord, operatorID int64, requestID string) (*customer.QuoteApproval, error) {
	err := r.base.Transaction(func(tx *gorm.DB) error {
		tx = tx.WithContext(ctx)
		var approval quoteApprovalRowFull
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", approvalID).Take(&approval).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return customer.ErrQuoteApprovalNotFound
			}
			return fmt.Errorf("lock approval %d: %w", approvalID, err)
		}
		if approval.Status != customer.QuoteApprovalPending {
			return customer.ErrQuoteApprovalNotPending
		}
		var quote quoteRowFull
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", approval.QuoteID).Take(&quote).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return customer.ErrQuoteNotFound
			}
			return fmt.Errorf("lock quote %d: %w", approval.QuoteID, err)
		}
		now := time.Now()
		for _, decision := range in.Decisions {
			res := tx.Table("customer_quote_approval_row").
				Where("id = ? AND approval_id = ? AND result = ?", decision.RowID, approvalID, customer.ApprovalRowPending).
				Updates(map[string]any{
					"result":     decision.Result,
					"reason":     nullableString(decision.Reason),
					"decided_by": operatorID,
					"decided_at": now,
				})
			if res.Error != nil {
				return fmt.Errorf("update approval row %d: %w", decision.RowID, res.Error)
			}
			if res.RowsAffected != 1 {
				// 并发下被别人先批了：整单回滚，让前端刷新。
				return customer.ErrQuoteApprovalNotPending
			}
		}
		var undecided int64
		if err := tx.Table("customer_quote_approval_row").
			Where("approval_id = ? AND result = ?", approvalID, customer.ApprovalRowPending).
			Count(&undecided).Error; err != nil {
			return fmt.Errorf("count pending rows: %w", err)
		}
		if undecided > 0 {
			return customer.ErrQuoteApprovalRows
		}
		var approved, rejected int64
		if err := tx.Table("customer_quote_approval_row").
			Where("approval_id = ? AND result = ?", approvalID, customer.ApprovalRowApproved).
			Count(&approved).Error; err != nil {
			return fmt.Errorf("count approved rows: %w", err)
		}
		if err := tx.Table("customer_quote_approval_row").
			Where("approval_id = ? AND result = ?", approvalID, customer.ApprovalRowRejected).
			Count(&rejected).Error; err != nil {
			return fmt.Errorf("count rejected rows: %w", err)
		}
		final := customer.ConclusionOf(int(approved), int(rejected))
		// 部分批准时报价单落 PARTIAL：既不能当「已批准」去全量开通，
		// 也不能退回草稿让销售改掉已经批过的价格。
		// 2026-12-07：审批结论只作用于「开通申请」，不再回写报价单状态（导出即定稿）。
		var opsAssignee, bizAssignee any
		if approved > 0 && in.OpsAssigneeID > 0 {
			opsAssignee = in.OpsAssigneeID
		}
		if approved > 0 {
			var locked int64
			if err := tx.Raw("SELECT id FROM customer_profile WHERE id=? FOR UPDATE", quote.CustomerID).Row().Scan(&locked); err != nil {
				return err
			}
			needs, err := needsBusinessForQuote(tx, approval.QuoteID)
			if err != nil {
				return err
			}
			if needs && in.BusinessAssigneeID <= 0 {
				return customer.ErrQuoteApprovalBizAssignee
			}
			if !needs {
				in.BusinessAssigneeID = 0
			}
			for _, id := range []int64{in.OpsAssigneeID, in.BusinessAssigneeID} {
				if id == 0 {
					continue
				}
				var eligible bool
				if err := tx.Raw(`SELECT EXISTS(SELECT 1 FROM internal_staff st JOIN role_grant g ON g.staff_id=st.id
              JOIN role r ON r.id=g.role_id WHERE st.id=? AND st.status='ACTIVE' AND r.code IN ('OPS','BUSINESS')
              AND (g.expires_at IS NULL OR g.expires_at>now()))`, id).Row().Scan(&eligible); err != nil {
					return err
				}
				if !eligible {
					return customer.ErrQuoteApprovalAssignee
				}
			}
		}
		if approved > 0 && in.BusinessAssigneeID > 0 {
			bizAssignee = in.BusinessAssigneeID
		}
		if err := tx.Table("customer_quote_approval").Where("id = ?", approvalID).Updates(map[string]any{
			"status":               final,
			"note":                 in.Note,
			"decided_by":           operatorID,
			"decided_at":           now,
			"updated_at":           now,
			"request_id":           requestID,
			"ops_assignee_id":      opsAssignee,
			"business_assignee_id": bizAssignee,
			// 结论一提交，草稿就该消失：留着会让下一次打开弹窗回填旧内容。
			"draft":          nil,
			"draft_saved_by": nil,
			"draft_saved_at": nil,
		}).Error; err != nil {
			return fmt.Errorf("update approval status: %w", err)
		}

		// 审批即派发：批准的模型立刻变成两条待办，落到刚指定的两个人头上。
		if approved > 0 {
			flowID, err := ensureCustomerFlow(tx, quote.CustomerID, approval.QuoteID, approvalID,
				in.BusinessAssigneeID > 0, in.OpsAssigneeID, in.BusinessAssigneeID, operatorID, requestID)
			if err != nil {
				return err
			}
			customerName := customerDisplayName(tx, quote.CustomerID)
			if err := enqueueCustomerTask(tx, taskKindCustomerModels, quote.CustomerID, flowID, in.OpsAssigneeID,
				"客户模型开通", customerName+" · "+fmt.Sprintf("%d 个模型", approved), operatorID, requestID); err != nil {
				return err
			}
			// 0.4.5 PRD 3.8：首次有效分派接入运营时自动确定客户长期责任人；
			// 若超级管理员已明确指定或已有责任人，保留原责任人不覆盖。
			if in.OpsAssigneeID > 0 {
				upd := tx.Exec(`
UPDATE customer_profile
   SET owner_sales_operator_id = ?, updated_at = now(), updated_by = ?
 WHERE id = ?
   AND owner_sales_operator_id IS NULL
   AND COALESCE(owner_assigned_by_admin, false) = false`, in.OpsAssigneeID, operatorID, quote.CustomerID)
				if upd.Error != nil {
					return fmt.Errorf("auto assign customer owner: %w", upd.Error)
				}
				if upd.RowsAffected > 0 {
					afterOwner, _ := json.Marshal(map[string]any{
						"owner_staff_id": in.OpsAssigneeID,
						"source":         "FIRST_OPS_ASSIGNMENT",
					})
					if err := tx.Exec(`
INSERT INTO operation_log (entity_type, entity_id, action, operator_id, operator_name_snapshot, "before", "after", reason, request_id, created_at)
VALUES ('customer_profile', ?, 'ASSIGN_OWNER', ?, COALESCE((SELECT name FROM internal_staff WHERE id = ?), ''),
        '{"owner_staff_id":null}'::jsonb, ?::jsonb, '首次有效分派接入运营自动确定客户责任人', NULLIF(?, ''), now())`,
						quote.CustomerID, operatorID, operatorID, string(afterOwner), requestID).Error; err != nil {
						return fmt.Errorf("audit auto assign customer owner: %w", err)
					}
				}
			}
			if in.BusinessAssigneeID > 0 {
				if err := enqueueCustomerTask(tx, taskKindCustomerContract, quote.CustomerID, flowID, in.BusinessAssigneeID,
					"合同与授信", customerName, operatorID, requestID); err != nil {
					return err
				}
			}
		}
		if err := r.audit.Record(ctx, AuditEntry{
			OperatorID: operatorID, OperatorRole: "STAFF",
			Action: "QUOTE_APPROVE", TargetType: "CUSTOMER_QUOTE", TargetID: approval.QuoteID,
			SourceType: "HUMAN", RequestID: requestID,
			AfterValue: map[string]any{
				"approval_id": approvalID, "result": final,
				"approved": approved, "rejected": rejected,
				"note": in.Note, "ops_assignee_id": in.OpsAssigneeID, "business_assignee_id": in.BusinessAssigneeID,
				"decisions": in.Decisions,
			},
		}); err != nil {
			return fmt.Errorf("audit quote approve: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return r.LoadQuoteApproval(ctx, approvalID)
}

// WithdrawQuoteApprovalTx 撤回：PENDING → WITHDRAWN，报价单回 DRAFT，撤回原因留痕。
func (r *CustomerSpecialRepo) WithdrawQuoteApprovalTx(ctx context.Context, approvalID int64, reason string, operatorID int64, requestID string) (*customer.QuoteApproval, error) {
	err := r.base.Transaction(func(tx *gorm.DB) error {
		tx = tx.WithContext(ctx)
		var approval quoteApprovalRowFull
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", approvalID).Take(&approval).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return customer.ErrQuoteApprovalNotFound
			}
			return fmt.Errorf("lock approval %d: %w", approvalID, err)
		}
		if approval.Status != customer.QuoteApprovalPending {
			return customer.ErrQuoteApprovalNotPending
		}
		if approval.SubmittedBy != operatorID {
			return customer.ErrQuoteApprovalNotOwner
		}
		now := time.Now()
		if err := tx.Table("customer_quote_approval").Where("id = ?", approvalID).Updates(map[string]any{
			"status":           customer.QuoteApprovalWithdrawn,
			"withdrawn_reason": reason,
			"decided_at":       now, "decided_by": operatorID,
			"draft": nil, "draft_saved_by": nil, "draft_saved_at": nil,
			"updated_at": now,
			"request_id": requestID,
		}).Error; err != nil {
			return fmt.Errorf("withdraw approval: %w", err)
		}
		if err := tx.Table("customer_quote").Where("id = ?", approval.QuoteID).Updates(map[string]any{
			"status":     gorm.Expr("CASE WHEN quote_no IS NOT NULL THEN ? ELSE ? END", customer.QuoteStatusFormal, customer.QuoteStatusDraft),
			"updated_at": now,
			"updated_by": operatorID,
			"request_id": requestID,
		}).Error; err != nil {
			return fmt.Errorf("restore quote status: %w", err)
		}
		if err := r.audit.Record(ctx, AuditEntry{
			OperatorID: operatorID, OperatorRole: "STAFF",
			Action: "QUOTE_WITHDRAW_APPROVAL", TargetType: "CUSTOMER_QUOTE", TargetID: approval.QuoteID,
			SourceType: "HUMAN", RequestID: requestID,
			AfterValue: map[string]any{"approval_id": approvalID, "status": customer.QuoteApprovalWithdrawn, "reason": reason},
		}); err != nil {
			return fmt.Errorf("audit quote withdraw: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return r.LoadQuoteApproval(ctx, approvalID)
}

// quoteApprovalHead 是「审批单 + 报价单当前状态」的联表读侧。
type quoteApprovalHead struct {
	Reprice            bool
	FlowID             int64
	QuoteNo            string
	ExportedAt         *time.Time
	SubmittedName      string
	DecidedName        string
	TaxRate            string
	SubjectAttribute   string
	ID                 int64      `gorm:"column:id"`
	QuoteID            int64      `gorm:"column:customer_quote_id"`
	Status             string     `gorm:"column:status"`
	ModelCount         int        `gorm:"column:model_count"`
	Note               *string    `gorm:"column:note"`
	SubmittedBy        int64      `gorm:"column:submitted_by"`
	SubmittedAt        time.Time  `gorm:"column:submitted_at"`
	DecidedBy          *int64     `gorm:"column:decided_by"`
	DecidedAt          *time.Time `gorm:"column:decided_at"`
	OpsAssigneeID      *int64     `gorm:"column:ops_assignee_id"`
	BusinessAssigneeID *int64     `gorm:"column:business_assignee_id"`
	WithdrawnReason    *string    `gorm:"column:withdrawn_reason"`
	PreviousApprovalID *int64     `gorm:"column:previous_approval_id"`
	DraftJSON          *string    `gorm:"column:draft_json"`
	DraftSavedBy       *int64     `gorm:"column:draft_saved_by"`
	DraftSavedAt       *time.Time `gorm:"column:draft_saved_at"`
	CustomerID         int64      `gorm:"column:customer_id"`
	CustomerName       string     `gorm:"column:customer_name"`
	QuoteVersion       int        `gorm:"column:quote_version"`
	QuoteStatus        string     `gorm:"column:quote_status"`
}

// LoadQuoteApproval 读审批单 + 逐模型行 + 报价单当前状态。
func (r *CustomerSpecialRepo) LoadQuoteApproval(ctx context.Context, approvalID int64) (*customer.QuoteApproval, error) {
	var head quoteApprovalHead
	err := r.txOf(ctx).Table("customer_quote_approval a").
		Select(`a.id, a.customer_quote_id, a.status, a.model_count, a.note, a.submitted_by,
		        a.submitted_at, a.decided_by, a.decided_at,
		        a.ops_assignee_id, a.business_assignee_id, a.withdrawn_reason, a.previous_approval_id,
		        a.draft::text AS draft_json, a.draft_saved_by, a.draft_saved_at,
		        q.customer_id, q.version_no AS quote_version, q.status AS quote_status,
		        q.quote_no, q.exported_at, sub.name AS submitted_name, dec.name AS decided_name,
		        q.snapshot->>'tax_rate' AS tax_rate, q.snapshot->>'subject_attribute' AS subject_attribute,
		        (SELECT f.id FROM onboarding_flow f
		          JOIN customer_onboarding_model m ON m.flow_id=f.id
		          JOIN customer_quote_approval_row ar ON ar.approval_id=a.id AND ar.standard_model_id=m.standard_model_id
		          WHERE f.kind='CUSTOMER' AND f.owner_id=q.customer_id AND f.customer_quote_id=q.id
		            AND ar.result='APPROVED' AND m.created_at>=a.submitted_at
                    AND NOT EXISTS (SELECT 1 FROM operation_log o WHERE o.entity_type='onboarding_flow' AND o.entity_id=f.id
                      AND o.action='START' AND o."after"->>'approval_id'<>a.id::text)
                    ORDER BY m.id LIMIT 1) AS flow_id,
		        (SELECT bool_and(EXISTS (
		          SELECT 1 FROM customer_resource_link l
		          LEFT JOIN resource old ON old.id=l.resource_id LEFT JOIN customer_quote active_quote ON active_quote.id=l.quote_id AND active_quote.customer_id=l.customer_profile_id
		          JOIN customer_quote_item qi ON qi.customer_quote_id=q.id
		          JOIN resource src ON src.id=qi.resource_id AND src.region=COALESCE(old.region,active_quote.exported_snapshot->'lines'->0->>'region')
		          WHERE l.customer_profile_id=q.customer_id AND l.standard_model_id=ar.standard_model_id
		            AND src.standard_model_id=ar.standard_model_id AND l.created_at<a.submitted_at
		            AND (NOT l.archived OR l.updated_at>a.submitted_at)))
		         FROM customer_quote_approval_row ar WHERE ar.approval_id=a.id) AS reprice,
		        COALESCE(NULLIF(q.exported_snapshot->>'customer_name',''), ls.legal_name, '') AS customer_name`).
		Joins("JOIN customer_quote q ON q.id = a.customer_quote_id").
		Joins("LEFT JOIN customer_profile cp ON cp.id = q.customer_id").
		Joins("LEFT JOIN legal_subject ls ON ls.id = cp.subject_id").
		Joins("LEFT JOIN internal_staff sub ON sub.id = a.submitted_by").
		Joins("LEFT JOIN internal_staff dec ON dec.id = a.decided_by").
		Where("a.id = ?", approvalID).
		Take(&head).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, fmt.Errorf("load quote approval %d: %w", approvalID, err)
	}
	var rows []quoteApprovalItemRow
	if err := r.txOf(ctx).Table("customer_quote_approval_row").
		Where("approval_id = ?", approvalID).
		Order("sort_no ASC, id ASC").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("load approval rows: %w", err)
	}
	out := &customer.QuoteApproval{
		Reprice: head.Reprice, FlowID: head.FlowID, QuoteNo: head.QuoteNo, ExportedAt: head.ExportedAt,
		SubmittedName: head.SubmittedName, DecidedName: head.DecidedName,
		TaxRate: head.TaxRate, SubjectAttribute: head.SubjectAttribute,
		ID: head.ID, QuoteID: head.QuoteID, Status: head.Status, ModelCount: head.ModelCount,
		SubmittedBy: head.SubmittedBy, SubmittedAt: head.SubmittedAt,
		DecidedBy: head.DecidedBy, DecidedAt: head.DecidedAt,
		CustomerID: head.CustomerID, CustomerName: head.CustomerName,
		QuoteVersion:       head.QuoteVersion,
		QuoteStatus:        head.QuoteStatus,
		OpsAssigneeID:      head.OpsAssigneeID,
		BusinessAssigneeID: head.BusinessAssigneeID,
		Rows:               make([]customer.QuoteApprovalRow, 0, len(rows)),
	}
	if head.Note != nil {
		out.Note = *head.Note
	}
	if head.PreviousApprovalID != nil {
		out.PreviousApprovalID = *head.PreviousApprovalID
	}
	if head.DraftJSON != nil && strings.TrimSpace(*head.DraftJSON) != "" {
		var draft customer.ApprovalDraft
		if err := json.Unmarshal([]byte(*head.DraftJSON), &draft); err == nil {
			draft.SavedBy = 0
			if head.DraftSavedBy != nil {
				draft.SavedBy = *head.DraftSavedBy
			}
			draft.SavedAt = head.DraftSavedAt
			out.Draft = &draft
		}
	}
	if head.WithdrawnReason != nil {
		out.WithdrawReason = *head.WithdrawnReason
	}
	// 后续办理：批准过的模型是否已建立客户资源接入（按客户 + 标准模型取当条有效 link）。
	// 读失败不阻断审批详情——办理状态是辅助信息，不能因为它让审批页打不开。
	linkState := make(map[int64][2]string, len(rows))
	if len(rows) > 0 {
		ids := make([]int64, 0, len(rows))
		for _, row := range rows {
			ids = append(ids, row.StandardModelID)
		}
		var linkRows []struct {
			StandardModelID int64   `gorm:"column:standard_model_id"`
			ResourceID      *string `gorm:"column:resource_id"`
			State           string  `gorm:"column:state"`
		}
		if err := r.txOf(ctx).Table("customer_resource_link").
			Select("standard_model_id, resource_id::text AS resource_id, state").
			Where("customer_profile_id = ? AND standard_model_id IN ? AND COALESCE(archived,false) = false", head.CustomerID, ids).
			Order("id DESC").
			Scan(&linkRows).Error; err == nil {
			for _, link := range linkRows {
				resourceID := ""
				if link.ResourceID != nil {
					resourceID = *link.ResourceID
				}
				if _, exists := linkState[link.StandardModelID]; !exists {
					linkState[link.StandardModelID] = [2]string{link.State, resourceID}
				}
			}
		}
	}

	for _, row := range rows {
		item := customer.QuoteApprovalRow{
			ID: row.ID, StandardModelID: row.StandardModelID, ModelName: row.ModelName,
			OfficialID: row.OfficialID, ItemCount: row.ItemCount, Result: row.Result,
			DecidedBy: row.DecidedBy, DecidedAt: row.DecidedAt,
		}
		if row.PriceMin != nil {
			item.PriceMin = trimDecimal(*row.PriceMin)
		}
		if row.PriceMax != nil {
			item.PriceMax = trimDecimal(*row.PriceMax)
		}
		if row.Reason != nil {
			item.Reason = *row.Reason
		}
		if len(row.PriceDetail) > 0 {
			item.PriceDetail = parseApprovalPriceItems(row.PriceDetail)
		}
		if link, ok := linkState[row.StandardModelID]; ok {
			item.HandlingState, item.ResourceID = link[0], link[1]
		}
		out.Rows = append(out.Rows, item)
	}
	return out, nil
}

// parseApprovalPriceItems 解析价目快照，并补齐展示所需的两件事：
// 去掉 numeric 尾零、按「客户单价 ÷ 官方价」算出报价系数。
//
// 系数不放 SQL 算：单价与官方价都是 decimal，除法要固定 4 位、要处理除零，
// 放在 Go 里能直接复用 decimal 且有单测兜底。
func parseApprovalPriceItems(raw []byte) []customer.ApprovalPriceItem {
	var items []customer.ApprovalPriceItem
	if len(raw) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil
	}
	for i := range items {
		items[i].Price = trimDecimal(items[i].Price)
		items[i].Amount = trimDecimal(items[i].Amount)
		if items[i].Coefficient == "" {
			items[i].Coefficient = customer.QuoteCoefficient(items[i].Price, items[i].Amount)
		}
	}
	return items
}

// ListQuoteApprovals 列审批单。customerID=0 表示跨客户（客户报价单页签的全局审批队列）。
//
// 带出客户名与销售名：原型列表直接显示「F2 虚构客户 a6 / 林舟」，
// 只回 ID 会让前端退化成「员工 #12」，审批人得靠记忆认人。
//
// 筛选对齐原型 3.10：销售 / 状态 / 时间 / 关键字。时间字段随阶段变——
// 待审批看「提交时间」，审批记录看「处理时间」，否则按提交时间筛历史会筛出一堆空行。
func (r *CustomerSpecialRepo) ListQuoteApprovals(ctx context.Context, q customer.QuoteApprovalQuery) ([]customer.QuoteApprovalSummary, error) {
	// 仓储也兜一次默认值：直接调仓储的调用方（测试/内部复用）不该因为漏填 limit 拿到空列表。
	if q.Limit <= 0 || q.Limit > 200 {
		q.Limit = 200
	}
	tx := r.txOf(ctx).Table("customer_quote_approval a").
		Select(`a.id, a.customer_quote_id AS quote_id, q.customer_id, a.status, a.model_count,
                progress.approved_count, COALESCE(progress.reprice,false) AS reprice, COALESCE(progress.flow_status,'') AS flow_status,
		        a.submitted_by, a.submitted_at, a.decided_by, a.decided_at,
		        COALESCE(NULLIF(q.exported_snapshot->>'customer_name',''), ls.legal_name, '') AS customer_name,
		        COALESCE(sub.name, '') AS submitted_name,
		        COALESCE(dec.name, '') AS decided_name`).
		Joins("JOIN customer_quote q ON q.id = a.customer_quote_id").
		Joins("LEFT JOIN customer_profile cp ON cp.id = q.customer_id").
		Joins("LEFT JOIN legal_subject ls ON ls.id = cp.subject_id").
		Joins("LEFT JOIN internal_staff sub ON sub.id = a.submitted_by").
		Joins("LEFT JOIN internal_staff dec ON dec.id = a.decided_by").
		// 审批明细只统计批准行。按当时的绑定判断销售改价，禁止用今天的状态覆盖历史。
		Joins(`LEFT JOIN LATERAL (
 SELECT count(*) AS approved_count,
        bool_and(EXISTS (SELECT 1 FROM customer_resource_link l LEFT JOIN resource old ON old.id=l.resource_id LEFT JOIN customer_quote active_quote ON active_quote.id=l.quote_id AND active_quote.customer_id=l.customer_profile_id
                        WHERE l.customer_profile_id=q.customer_id AND l.standard_model_id=ar.standard_model_id
                        AND COALESCE(old.region,active_quote.exported_snapshot->'lines'->0->>'region')=work.region AND l.created_at<a.submitted_at
                        AND (NOT l.archived OR l.updated_at>a.submitted_at))) AS reprice,
        CASE WHEN bool_or(work.status='PENDING') THEN 'PROCESSING'
             WHEN bool_or(work.status='OPENED') THEN 'COMPLETED'
             WHEN bool_and(work.status='CANCELED') THEN 'CANCELED' END AS flow_status
 FROM customer_quote_approval_row ar
 LEFT JOIN LATERAL (
   SELECT m.status,r.region FROM onboarding_flow f
   JOIN customer_onboarding_model m ON m.flow_id=f.id
   JOIN resource r ON r.id=m.resource_id
   WHERE f.kind='CUSTOMER' AND f.owner_id=q.customer_id AND f.customer_quote_id=a.customer_quote_id
     AND m.standard_model_id=ar.standard_model_id AND m.created_at>=a.submitted_at
     AND NOT EXISTS (SELECT 1 FROM operation_log o WHERE o.entity_type='onboarding_flow' AND o.entity_id=f.id
                      AND o.action='START' AND o."after"->>'approval_id'<>a.id::text)
   ORDER BY m.id LIMIT 1
 ) work ON true
 WHERE ar.approval_id=a.id AND ar.result='APPROVED'
) progress ON true`)
	if q.CustomerID > 0 {
		tx = tx.Where("q.customer_id = ?", q.CustomerID)
	}
	// 阶段即状态：待审批 = PENDING，审批记录 = 其余全部（已分派/部分批准/已驳回/已撤回）。
	switch q.Stage {
	case customer.ApprovalStagePending:
		tx = tx.Where("a.status = ?", customer.QuoteApprovalPending)
	case customer.ApprovalStageHistory:
		tx = tx.Where("a.status <> ?", customer.QuoteApprovalPending)
	}
	if q.Status != "" {
		tx = tx.Where("a.status = ?", q.Status)
	}
	if q.SubmittedBy > 0 {
		tx = tx.Where("a.submitted_by = ?", q.SubmittedBy)
	}
	if keyword := strings.TrimSpace(q.Keyword); keyword != "" {
		like := "%" + keyword + "%"
		tx = tx.Where("(ls.legal_name ILIKE ? OR CAST(a.customer_quote_id AS text) = ?)", like, keyword)
	}
	timeField := "a.submitted_at"
	if q.Stage == customer.ApprovalStageHistory {
		timeField = "a.decided_at"
	}
	if q.DateFrom != nil {
		tx = tx.Where(timeField+" >= ?", *q.DateFrom)
	}
	if q.DateTo != nil {
		tx = tx.Where(timeField+" <= ?", *q.DateTo)
	}
	var rows []struct {
		ID            int64      `gorm:"column:id"`
		QuoteID       int64      `gorm:"column:quote_id"`
		CustomerID    int64      `gorm:"column:customer_id"`
		CustomerName  string     `gorm:"column:customer_name"`
		Status        string     `gorm:"column:status"`
		ModelCount    int        `gorm:"column:model_count"`
		ApprovedCount int        `gorm:"column:approved_count"`
		Reprice       bool       `gorm:"column:reprice"`
		FlowStatus    string     `gorm:"column:flow_status"`
		SubmittedBy   int64      `gorm:"column:submitted_by"`
		SubmittedName string     `gorm:"column:submitted_name"`
		SubmittedAt   time.Time  `gorm:"column:submitted_at"`
		DecidedBy     *int64     `gorm:"column:decided_by"`
		DecidedName   string     `gorm:"column:decided_name"`
		DecidedAt     *time.Time `gorm:"column:decided_at"`
	}
	if err := tx.Order(timeField + " DESC NULLS LAST, a.id DESC").Limit(q.Limit).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list quote approvals: %w", err)
	}
	out := make([]customer.QuoteApprovalSummary, 0, len(rows))
	for _, row := range rows {
		out = append(out, customer.QuoteApprovalSummary{
			ID: row.ID, QuoteID: row.QuoteID, CustomerID: row.CustomerID, CustomerName: row.CustomerName,
			Status: row.Status, ModelCount: row.ModelCount, ApprovedCount: row.ApprovedCount, Reprice: row.Reprice, FlowStatus: row.FlowStatus,
			SubmittedBy: row.SubmittedBy, SubmittedName: row.SubmittedName, SubmittedAt: row.SubmittedAt,
			DecidedBy: row.DecidedBy, DecidedName: row.DecidedName, DecidedAt: row.DecidedAt,
		})
	}
	return out, nil
}

// SaveQuoteApprovalDraft 存/清审批草稿（原型「保存进度」）。
//
// draft 传 nil = 清空（提交结论时调用）。只更新草稿三列，不碰 status 与逐模型行，
// 这样「存了草稿」不会影响待审批队列的任何统计。
func (r *CustomerSpecialRepo) SaveQuoteApprovalDraft(ctx context.Context, approvalID int64, draft *customer.ApprovalDraft, operatorID int64, requestID string) error {
	updates := map[string]any{
		"draft":          nil,
		"draft_saved_by": nil,
		"draft_saved_at": nil,
		"updated_at":     time.Now(),
		"request_id":     requestID,
	}
	if draft != nil {
		payload, err := json.Marshal(draft)
		if err != nil {
			return fmt.Errorf("marshal approval draft: %w", err)
		}
		updates["draft"] = gorm.Expr("?::jsonb", string(payload))
		updates["draft_saved_by"] = operatorID
		updates["draft_saved_at"] = time.Now()
	}
	res := r.txOf(ctx).Table("customer_quote_approval").
		Where("id = ? AND status = ?", approvalID, customer.QuoteApprovalPending).
		Updates(updates)
	if res.Error != nil {
		return fmt.Errorf("save approval draft %d: %w", approvalID, res.Error)
	}
	if res.RowsAffected == 0 {
		return customer.ErrQuoteApprovalNotPending
	}
	return nil
}

// trimDecimal 去掉 numeric::text 尾部的零（12.00000000 → 12）。
func trimDecimal(raw string) string {
	text := strings.TrimSpace(raw)
	if !strings.Contains(text, ".") {
		return text
	}
	text = strings.TrimRight(text, "0")
	return strings.TrimSuffix(text, ".")
}

func nullableString(value string) any {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return value
}

// 审批通过后派发的两类待办（对齐原型工作台里的「客户模型开通」「合同与授信」）。
//
// biz_id 存 customer_profile.id 而不是待办自己的 id：工作台点「详情」要直接落到客户详情，
// 收件箱据此拼 /internal/customers/{id}?tab=...。
const (
	taskKindCustomerModels   = "CUSTOMER_MODELS"
	taskKindCustomerContract = "CUSTOMER_CONTRACT"
)

// StaffCanApproveCustomerQuote 读审批标记位（迁移 000066）。
//
// 为什么不用权限点 M9:A：种子数据把 M9:A 也给了销售，于是销售能看见审批队列、
// 甚至能批自己的价（只被"不能自审"挡一半）。报价审批只由管理岗处理，用标记位表达。
func (r *CustomerSpecialRepo) StaffCanApproveCustomerQuote(ctx context.Context, staffID int64) (bool, error) {
	if staffID <= 0 {
		return false, nil
	}
	var allowed bool
	if err := r.txOf(ctx).Raw(
		`SELECT COALESCE(can_approve_customer_quote, FALSE) AND status = 'ACTIVE'
		   FROM internal_staff WHERE id = ?`, staffID).Scan(&allowed).Error; err != nil {
		return false, fmt.Errorf("load staff approve flag: %w", err)
	}
	return allowed, nil
}

// CustomerNeedsBusiness 按报价目标平台核对当前合同、授信与仍在办理的商务节点。
func (r *CustomerSpecialRepo) CustomerNeedsBusiness(ctx context.Context, quoteID int64) (bool, error) {
	return needsBusinessForQuote(r.txOf(ctx), quoteID)
}

func needsBusinessForQuote(tx *gorm.DB, quoteID int64) (bool, error) {
	query := `SELECT NOT (` + customer.BusinessCoverageSQL("contract", "credit_line", "q.customer_id", "src.region") + ` OR EXISTS (
      SELECT 1 FROM onboarding_flow f JOIN onboarding_node n ON n.flow_id=f.id AND n.enabled
      JOIN customer_onboarding_model m ON m.flow_id=f.id JOIN resource r ON r.id=m.resource_id
      WHERE f.kind='CUSTOMER' AND f.owner_id=q.customer_id AND f.status='PROCESSING'
      AND n.node_key='CONTRACT' AND n.status='IN_PROGRESS' AND r.region=src.region))
      FROM customer_quote q JOIN customer_quote_item qi ON qi.customer_quote_id=q.id
      JOIN resource src ON src.id=qi.resource_id WHERE q.id=? LIMIT 1`
	var needs bool
	err := tx.Raw(query, quoteID).Row().Scan(&needs)
	return needs, err
}

// 每次审批创建独立办理批次。提交审批时已按客户加锁并校验模型互斥。
func ensureCustomerFlow(tx *gorm.DB, customerID, quoteID, approvalID int64, needsBusiness bool, opsAssigneeID, bizAssigneeID, operatorID int64, requestID string) (int64, error) {
	if customerID <= 0 {
		return 0, nil
	}
	currentNode := "CONFIG"
	if needsBusiness {
		currentNode = "CONTRACT"
	}
	var quoteArg any
	if quoteID > 0 {
		quoteArg = quoteID
	}
	var flowID int64
	if err := tx.Raw(`INSERT INTO onboarding_flow (kind, owner_id, status, current_node, customer_quote_id)
      VALUES ('CUSTOMER', ?, 'PROCESSING', ?, ?) RETURNING id`, customerID, currentNode, quoteArg).Row().Scan(&flowID); err != nil {
		return 0, fmt.Errorf("insert customer flow: %w", err)
	}
	// 合同与授信、模型接入是两条**并行**的办理线（业务已明确：互不阻塞）。
	// 以前首单把 CONFIG 挂成 WAITING_PREDECESSOR 等合同完成，技术代理人虽然拿到了
	// 「客户模型开通」待办，但节点不可办，等于没有待办（2026-11-18 PM 反馈）。
	if needsBusiness {
		if err := insertFlowNode(tx, flowID, "CONTRACT", "IN_PROGRESS", bizAssigneeID); err != nil {
			return 0, err
		}
		if err := insertFlowNode(tx, flowID, "CONFIG", "IN_PROGRESS", opsAssigneeID); err != nil {
			return 0, err
		}
	} else if err := insertFlowNode(tx, flowID, "CONFIG", "IN_PROGRESS", opsAssigneeID); err != nil {
		return 0, err
	}
	// 本次批准的模型 × 该报价明细里的来源，直接成为流程的模型明细。
	// 一个模型在一张报价里只有一条来源（报价行按模型聚合），MIN 只是保证取数确定性。
	if approvalID > 0 && quoteID > 0 {
		if err := tx.Exec(`INSERT INTO customer_onboarding_model (flow_id, standard_model_id, resource_id)
		                   SELECT ?, r.standard_model_id, MIN(cqi.resource_id)
		                     FROM customer_quote_approval_row r
		                     JOIN customer_quote_item cqi ON cqi.customer_quote_id = ?
		                     JOIN resource res ON res.id = cqi.resource_id
		                    WHERE r.approval_id = ? AND r.result = ?
		                      AND res.standard_model_id = r.standard_model_id
		                    GROUP BY r.standard_model_id
		                   ON CONFLICT (flow_id, resource_id) DO NOTHING`,
			flowID, quoteID, approvalID, customer.ApprovalRowApproved).Error; err != nil {
			return 0, fmt.Errorf("seed onboarding models flow=%d: %w", flowID, err)
		}
	}
	// 与开通模块的审计同一张表、同一 entity_type，审批详情里串起来看得到。
	if err := tx.Exec(`INSERT INTO operation_log (entity_type, entity_id, action, operator_id, operator_name_snapshot,
	                                           "after", request_id, created_at)
	                   VALUES ('onboarding_flow', ?, 'START', ?,
	                           (SELECT name FROM internal_staff WHERE id = ?), ?::jsonb, ?, now())`,
		flowID, operatorID, operatorID,
		fmt.Sprintf(`{"from":"quote-approval","customer_id":%d,"quote_id":%d,"approval_id":%d,"first_order":%t,"current_node":%q}`,
			customerID, quoteID, approvalID, needsBusiness, currentNode),
		nullableString(requestID)).Error; err != nil {
		return 0, fmt.Errorf("audit customer flow start: %w", err)
	}
	return flowID, nil
}

// insertFlowNode 建一个开通节点；assignee 为 0 时不指派（老数据兜底）。
func insertFlowNode(tx *gorm.DB, flowID int64, key, status string, assigneeID int64) error {
	var assignee any
	if assigneeID > 0 {
		assignee = assigneeID
	}
	if err := tx.Exec(`INSERT INTO onboarding_node (flow_id, node_key, status, assignee_id)
	                   VALUES (?, ?, ?, ?)
	                   ON CONFLICT (flow_id, node_key) DO NOTHING`, flowID, key, status, assignee).Error; err != nil {
		return fmt.Errorf("insert onboarding node %s: %w", key, err)
	}
	return nil
}

// enqueueCustomerTask 在审批事务内派一条待办。
//
// 去重口径（2026-11-20 改为按流程）：同一条开通流程的同类待办只派一次。
// 不同报价 = 不同流程 → 各自派一条，互不影响（这正是多通道要的行为）。
//
// 为什么不再按「该客户有没有未办完的同类待办」判：那会让第二张报价的待办派不出来，
// 而收件箱又按"该客户任意流程的节点完成"把待办刷成 DONE——审批通过却无人办理。
func enqueueCustomerTask(tx *gorm.DB, bizType string, customerID, flowID, assigneeID int64, title, bizObject string, operatorID int64, requestID string) error {
	if assigneeID <= 0 || customerID <= 0 {
		return nil
	}
	var active int64
	const activeQuery = `
		SELECT count(*) FROM todo_task t
		 WHERE t.biz_type = ? AND t.biz_id = ? AND t.status = 'OPEN'
		   AND COALESCE(t.flow_id, 0) = ?`
	if err := tx.Raw(activeQuery, bizType, customerID, flowID).Scan(&active).Error; err != nil {
		return fmt.Errorf("check active todo %s/%d/flow=%d: %w", bizType, customerID, flowID, err)
	}
	if active > 0 {
		// 同一条流程已经派过：审批重复提交时保持原样，不重复派、也不改派。
		return nil
	}
	var flowArg any
	if flowID > 0 {
		flowArg = flowID
	}
	now := time.Now()
	if err := tx.Table("todo_task").Create(map[string]any{
		"biz_type":    bizType,
		"biz_id":      customerID,
		"flow_id":     flowArg,
		"assignee_id": assigneeID,
		"title":       title,
		"priority":    "MID",
		"status":      "OPEN",
		"created_at":  now,
		"updated_at":  now,
		"created_by":  operatorID,
		"request_id":  requestID,
	}).Error; err != nil {
		return fmt.Errorf("insert todo %s/%d/flow=%d: %w", bizType, customerID, flowID, err)
	}
	return nil
}

// customerDisplayName 取客户展示名（legal_subject.legal_name），取不到时退化成 ID。
func customerDisplayName(tx *gorm.DB, customerID int64) string {
	var name string
	if err := tx.Table("customer_profile cp").
		Select("COALESCE(ls.legal_name, '')").
		Joins("LEFT JOIN legal_subject ls ON ls.id = cp.subject_id").
		Where("cp.id = ?", customerID).
		Scan(&name).Error; err != nil || strings.TrimSpace(name) == "" {
		return fmt.Sprintf("客户 #%d", customerID)
	}
	return name
}
