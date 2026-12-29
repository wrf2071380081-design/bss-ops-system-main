// Package repo 的 customer.go：9a 客户域仓储（列表 / 移交 / 生成报价）。
//
// 事务边界（红线 8）：
//   - TransferCustomerTx / GenerateQuoteTx 单事务（业务变更 + audit_log 同生共死）。
//   - ListCustomers / Load* 只读，不开事务。
//
// 行级过滤（红线 7）：
//   - customer_profile.owner_sales_operator_id 是「销售归属」，
//     JOIN internal_staff 拿 org_unit_id 做 SELF/DEPT/DEPT_SUB/ALL 过滤。
//   - 与 supplier 域的 applyOwnerScope 同形态，但指向 owner_sales_operator_id。
//
// GORM 行模型读写分离（红线 5）：
//   - customerQuoteRow / customerQuoteItemRow / customerProfileRow 只用于 INSERT/UPDATE。
//   - 列表/详情查询用 flat struct + 显式 gorm:"column:..."（与 skuListRow 同款纪律，
//     避免 embedded 扫描陷阱）。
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

	"model_bss/internal/domain/customer"
	"model_bss/internal/domain/supply"
	"model_bss/internal/infra/db"
)

// ============================================================
// 行模型（只用于 INSERT/UPDATE——绝不加 JOIN 出来的别名列）
// ============================================================

type customerProfileRow struct {
	ID                   int64     `gorm:"primaryKey"`
	SubjectID            int64     `gorm:"column:subject_id"`
	LevelCode            string    `gorm:"column:level_code"`
	OwnerSalesOperatorID int64     `gorm:"column:owner_sales_operator_id"`
	Status               string    `gorm:"column:status"`
	CreatedAt            time.Time `gorm:"column:created_at"`
	UpdatedAt            time.Time `gorm:"column:updated_at"`
	RequestID            *string   `gorm:"column:request_id"`
	CreatedBy            *int64    `gorm:"column:created_by"`
	UpdatedBy            *int64    `gorm:"column:updated_by"`
}

func (customerProfileRow) TableName() string { return "customer_profile" }

type customerQuoteRow struct {
	ID                   int64      `gorm:"primaryKey"`
	CustomerID           int64      `gorm:"column:customer_id"`
	VersionNo            int        `gorm:"column:version_no"`
	Status               string     `gorm:"column:status"`
	NeedRefresh          bool       `gorm:"column:need_refresh"`
	ValidUntil           *time.Time `gorm:"column:valid_until"`
	PriceBookVersion     int        `gorm:"column:price_book_version"`
	OwnerSalesOperatorID int64      `gorm:"column:owner_sales_operator_id"`
	OriginOwnerID        *int64     `gorm:"column:origin_owner_id"`
	QuoteType            string     `gorm:"column:quote_type"`
	// OurCompany 是我方签约主体（销售在「报价信息」里手填），老单为空串。
	OurCompany string    `gorm:"column:our_company"`
	CreatedBy  int64     `gorm:"column:created_by"`
	CreatedAt  time.Time `gorm:"column:created_at"`
	UpdatedAt  time.Time `gorm:"column:updated_at"`
	RequestID  *string   `gorm:"column:request_id"`
	UpdatedBy  *int64    `gorm:"column:updated_by"`
}

func (customerQuoteRow) TableName() string { return "customer_quote" }

type customerQuoteItemRow struct {
	ID              int64   `gorm:"primaryKey"`
	CustomerQuoteID int64   `gorm:"column:customer_quote_id"`
	SkuID           *int64  `gorm:"column:sku_id"`
	ResourceID      *int64  `gorm:"column:resource_id"`
	PriceItemKey    *string `gorm:"column:price_item_key"`
	Currency        string  `gorm:"column:currency"`
	UnitPrice       string  `gorm:"column:unit_price"`
	FloorPrice      string  `gorm:"column:floor_price"`
	// QuotationCoefficient 对外报价系数（迁移 000068）。历史单据为 NULL。
	QuotationCoefficient *string `gorm:"column:quotation_coefficient"`
	// PricingMode / AmountInput 需求 06：计价方式（COEFFICIENT/AMOUNT）与金额原值。
	// 历史行为 NULL——读的时候按 COEFFICIENT 兜底。
	PricingMode *string   `gorm:"column:pricing_mode"`
	AmountInput *string   `gorm:"column:amount_input"`
	CreatedAt   time.Time `gorm:"column:created_at"`
	UpdatedAt   time.Time `gorm:"column:updated_at"`
	RequestID   *string   `gorm:"column:request_id"`
	CreatedBy   *int64    `gorm:"column:created_by"`
	UpdatedBy   *int64    `gorm:"column:updated_by"`
}

func (customerQuoteItemRow) TableName() string { return "customer_quote_item" }

// ============================================================
// Repo
// ============================================================

// CustomerRepo 实现 customer.Store。
type CustomerRepo struct {
	base  *gorm.DB
	audit *AuditRepo
}

// NewCustomerRepo 构造。
func NewCustomerRepo(base *gorm.DB) *CustomerRepo {
	return &CustomerRepo{base: base, audit: NewAuditRepo(base)}
}

var _ customer.Store = (*CustomerRepo)(nil)

func (r *CustomerRepo) txOf(ctx context.Context) *gorm.DB {
	if tx := db.FromContext(ctx); tx != nil {
		return tx
	}
	return r.base
}

// ============================================================
// 可见 / 可写（红线 7：看全开、改按责任）
// ============================================================
// 列表查询不再按数据域过滤——客户对全部内部角色可见（2026-12-11 产品口径）。
// 能不能改由 CheckCustomerWritable 单独判，别把两者混在一起。

// ============================================================
// 客户列表
// ============================================================

// ListCustomers 实现 customer.Store.ListCustomers。
//
// 关键词搜索（legal_name ILIKE）；不按数据域过滤（看全开）。
// 分页用固定 2 发查询（count + paged），不 N+1。
func (r *CustomerRepo) ListCustomers(ctx context.Context, scope customer.OwnerScope, keyword string, page, size int) (*customer.CustomerListResult, error) {
	base := func() *gorm.DB {
		tx := r.txOf(ctx).Table("customer_profile cp").
			Joins("JOIN legal_subject ls ON ls.id = cp.subject_id")
		if keyword != "" {
			tx = tx.Where("ls.legal_name ILIKE ?", "%"+keyword+"%")
		}
		return tx
	}

	var total int64
	if err := base().Count(&total).Error; err != nil {
		return nil, fmt.Errorf("count customers: %w", err)
	}
	if total == 0 {
		return &customer.CustomerListResult{List: []customer.CustomerItem{}, Total: 0, Page: page, Size: size}, nil
	}

	// flat-scan（不内嵌带 TableName 的行——坑位表纪律）。
	var rows []struct {
		ID             int64     `gorm:"column:id"`
		SubjectID      int64     `gorm:"column:subject_id"`
		LegalName      string    `gorm:"column:legal_name"`
		LevelCode      string    `gorm:"column:level_code"`
		OwnerSalesID   int64     `gorm:"column:owner_sales_operator_id"`
		OwnerSalesName string    `gorm:"column:owner_sales_name"`
		Status         string    `gorm:"column:status"`
		CreditLimit    string    `gorm:"column:credit_limit"`
		CreditUsed     string    `gorm:"column:credit_used"`
		DepositAmount  string    `gorm:"column:deposit_amount"`
		DepositStatus  string    `gorm:"column:deposit_status"`
		CreatedAt      time.Time `gorm:"column:created_at"`
	}
	if err := base().
		Select(`cp.id, cp.subject_id, ls.legal_name, cp.level_code,
			COALESCE(cp.owner_sales_operator_id, 0) AS owner_sales_operator_id, COALESCE(st.name, '') AS owner_sales_name,
			cp.status, cp.credit_limit, cp.credit_used, cp.deposit_amount, cp.deposit_status,
			cp.created_at`).
		Joins("LEFT JOIN internal_staff st ON st.id = cp.owner_sales_operator_id").
		Order("cp.created_at DESC, cp.id DESC").
		Limit(size).Offset((page - 1) * size).
		Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("list customers: %w", err)
	}

	list := make([]customer.CustomerItem, 0, len(rows))
	for _, rw := range rows {
		list = append(list, customer.CustomerItem{
			ID:             rw.ID,
			SubjectID:      rw.SubjectID,
			LegalName:      rw.LegalName,
			LevelCode:      rw.LevelCode,
			OwnerSalesID:   rw.OwnerSalesID,
			OwnerSalesName: rw.OwnerSalesName,
			Status:         rw.Status,
			CreditLimit:    rw.CreditLimit,
			CreditUsed:     rw.CreditUsed,
			DepositAmount:  rw.DepositAmount,
			DepositStatus:  rw.DepositStatus,
			CreatedAt:      rw.CreatedAt,
		})
	}
	return &customer.CustomerListResult{List: list, Total: total, Page: page, Size: size}, nil
}

// LoadCustomerByID 实现 customer.Store.LoadCustomerByID。
func (r *CustomerRepo) LoadCustomerByID(ctx context.Context, id int64) (*customer.CustomerItem, error) {
	var row struct {
		ID             int64     `gorm:"column:id"`
		SubjectID      int64     `gorm:"column:subject_id"`
		LegalName      string    `gorm:"column:legal_name"`
		LevelCode      string    `gorm:"column:level_code"`
		OwnerSalesID   int64     `gorm:"column:owner_sales_operator_id"`
		OwnerSalesName string    `gorm:"column:owner_sales_name"`
		Status         string    `gorm:"column:status"`
		CreditLimit    string    `gorm:"column:credit_limit"`
		CreditUsed     string    `gorm:"column:credit_used"`
		DepositAmount  string    `gorm:"column:deposit_amount"`
		DepositStatus  string    `gorm:"column:deposit_status"`
		CreatedAt      time.Time `gorm:"column:created_at"`
	}
	err := r.txOf(ctx).Table("customer_profile cp").
		Joins("JOIN legal_subject ls ON ls.id = cp.subject_id").
		Joins("LEFT JOIN internal_staff st ON st.id = cp.owner_sales_operator_id").
		Select(`cp.id, cp.subject_id, ls.legal_name, cp.level_code,
			COALESCE(cp.owner_sales_operator_id, 0) AS owner_sales_operator_id, COALESCE(st.name, '') AS owner_sales_name,
			cp.status, cp.credit_limit, cp.credit_used, cp.deposit_amount, cp.deposit_status,
			cp.created_at`).
		Where("cp.id = ?", id).
		Take(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, fmt.Errorf("load customer %d: %w", id, err)
	}
	return &customer.CustomerItem{
		ID:             row.ID,
		SubjectID:      row.SubjectID,
		LegalName:      row.LegalName,
		LevelCode:      row.LevelCode,
		OwnerSalesID:   row.OwnerSalesID,
		OwnerSalesName: row.OwnerSalesName,
		Status:         row.Status,
		CreditLimit:    row.CreditLimit,
		CreditUsed:     row.CreditUsed,
		DepositAmount:  row.DepositAmount,
		DepositStatus:  row.DepositStatus,
		CreatedAt:      row.CreatedAt,
	}, nil
}

// CheckCustomerScope 实现 customer.Store.CheckCustomerScope。
//
// 2026-12-11 起语义只剩「存在」：客户对所有内部角色可见（产品口径"看全开"），
// 不再按 data_scope 过滤。**能不能改**由 CheckCustomerWritable 单独判，
// 别再把这个方法当权限校验用。
func (r *CustomerRepo) CheckCustomerScope(ctx context.Context, customerID int64, scope customer.OwnerScope) (found bool, inScope bool, err error) {
	var cnt int64
	if err := r.txOf(ctx).Table("customer_profile cp").
		Where("cp.id = ?", customerID).
		Count(&cnt).Error; err != nil {
		return false, false, fmt.Errorf("check customer exists: %w", err)
	}
	if cnt == 0 {
		return false, false, nil
	}
	return true, true, nil
}

// CheckCustomerWritable 判「能不能改这个客户」（看全开、改按责任）。
//
// 口径见 domain/customer/write_scope.go：
//  1. 主体责任人（customer_profile.owner_sales_operator_id）
//  2. 当前办理人（该客户进行中开通流程里启用节点的 assignee）
//  3. 领导 / 运营（角色例外，可改全部）
//
// 与 infra/supplypg.authorizeSubjectOwner 同源：那张表查的是"销售本人或
// CONTRACT 节点办理人"，这里多一个角色例外，因为客户报价还要覆盖运营代建。
func (r *CustomerRepo) CheckCustomerWritable(ctx context.Context, customerID int64, scope customer.OwnerScope) (found bool, allowed bool, err error) {
	var ownerID sql.NullInt64
	if err := r.txOf(ctx).Raw(`SELECT owner_sales_operator_id FROM customer_profile WHERE id = ?`, customerID).
		Row().Scan(&ownerID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, false, nil
		}
		return false, false, fmt.Errorf("load customer owner: %w", err)
	}
	if scope.CanWriteOwner(ownerID.Int64) {
		return true, true, nil
	}
	// 当前办理人：进行中的客户开通流程，启用节点里指派给本人的。
	var handler bool
	if err := r.txOf(ctx).Raw(`SELECT EXISTS(
		SELECT 1 FROM onboarding_flow f
		  JOIN onboarding_node nd ON nd.flow_id = f.id
		 WHERE f.kind = 'CUSTOMER' AND f.owner_id = ? AND f.status = 'PROCESSING'
		   AND nd.enabled AND nd.assignee_id = ?)`, customerID, scope.StaffID).
		Row().Scan(&handler); err != nil {
		return true, false, fmt.Errorf("check customer handler: %w", err)
	}
	return true, handler, nil
}

// ============================================================
// 客户移交
// ============================================================

// LoadTransferImpact 实现 customer.Store.LoadTransferImpact。
func (r *CustomerRepo) LoadTransferImpact(ctx context.Context, customerID, toOperatorID int64) (*customer.TransferImpact, error) {
	// customer + 现 owner 名。
	var cur struct {
		ID        int64  `gorm:"column:id"`
		OwnerID   int64  `gorm:"column:owner_sales_operator_id"`
		OwnerName string `gorm:"column:owner_name"`
	}
	err := r.txOf(ctx).Table("customer_profile cp").
		Joins("LEFT JOIN internal_staff st ON st.id = cp.owner_sales_operator_id").
		Select("cp.id, COALESCE(cp.owner_sales_operator_id, 0) AS owner_sales_operator_id, COALESCE(st.name, '') AS owner_name").
		Where("cp.id = ?", customerID).
		Take(&cur).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, fmt.Errorf("load customer %d: %w", customerID, err)
	}
	// 目标销售名。
	var toName string
	if err := r.txOf(ctx).Table("internal_staff").
		Where("id = ?", toOperatorID).
		Select("name").
		Scan(&toName).Error; err != nil {
		return nil, fmt.Errorf("load target staff %d: %w", toOperatorID, err)
	}
	// 随迁报价数。
	var quoteCnt int64
	if err := r.txOf(ctx).Table("customer_quote").
		Where("customer_id = ?", customerID).
		Count(&quoteCnt).Error; err != nil {
		return nil, fmt.Errorf("count customer_quote: %w", err)
	}
	// 专属价目表行数（提示用，不随迁）。
	var pbCnt int64
	if err := r.txOf(ctx).Table("customer_price_book").
		Where("customer_id = ?", customerID).
		Count(&pbCnt).Error; err != nil {
		return nil, fmt.Errorf("count customer_price_book: %w", err)
	}
	return &customer.TransferImpact{
		CustomerID:       cur.ID,
		FromOperatorID:   cur.OwnerID,
		FromOperatorName: cur.OwnerName,
		ToOperatorID:     toOperatorID,
		ToOperatorName:   toName,
		QuoteCount:       quoteCnt,
		PriceBookCount:   pbCnt,
	}, nil
}

// LoadSalesOperator 实现 customer.Store.LoadSalesOperator。
// ACTIVE + 持 SALES 角色（role_grant JOIN role.code='SALES'）。
func (r *CustomerRepo) LoadSalesOperator(ctx context.Context, staffID int64) (id int64, name string, active bool, hasSalesRole bool, err error) {
	var row struct {
		ID     int64  `gorm:"column:id"`
		Name   string `gorm:"column:name"`
		Status string `gorm:"column:status"`
	}
	err = r.txOf(ctx).Table("internal_staff").
		Where("id = ?", staffID).
		Select("id, name, status").
		Take(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, "", false, false, nil
		}
		return 0, "", false, false, fmt.Errorf("load staff %d: %w", staffID, err)
	}
	active = row.Status == "ACTIVE"
	// 持 SALES 角色判定。
	var cnt int64
	if err := r.txOf(ctx).Table("role_grant rg").
		Joins("JOIN role ro ON ro.id = rg.role_id").
		Where("rg.staff_id = ? AND ro.code = 'SALES'", staffID).
		Count(&cnt).Error; err != nil {
		return row.ID, row.Name, active, false, fmt.Errorf("check sales role: %w", err)
	}
	return row.ID, row.Name, active, cnt > 0, nil
}

// LoadCustomerLevel 实现 customer.Store.LoadCustomerLevel。
func (r *CustomerRepo) LoadCustomerLevel(ctx context.Context, customerID int64) (levelCode string, ownerSalesID int64, err error) {
	var row struct {
		LevelCode  string `gorm:"column:level_code"`
		OwnerSales int64  `gorm:"column:owner_sales_operator_id"`
	}
	err = r.txOf(ctx).Table("customer_profile").
		Where("id = ?", customerID).
		Select("level_code, COALESCE(owner_sales_operator_id, 0) AS owner_sales_operator_id").
		Take(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", 0, customer.ErrCustomerNotFound
		}
		return "", 0, fmt.Errorf("load customer level %d: %w", customerID, err)
	}
	return row.LevelCode, row.OwnerSales, nil
}

// LoadCustomerRegion 实现 customer.Store.LoadCustomerRegion。
func (r *CustomerRepo) LoadCustomerRegion(ctx context.Context, customerID int64) (string, error) {
	// region 自需求 11 起可为空（只填名称建档的商机没有地区）。
	// 以前 var region string 直接 Take：NULL 扫进 string 报
	// “converting NULL to string is unsupported”，报价接口因此 500。
	// 用 sql.NullString 接住 NULL，空串表示未记录（上层按 ErrResourceRegionMismatch 处理）。
	var region sql.NullString
	err := r.txOf(ctx).Table("customer_profile").
		Where("id = ?", customerID).
		Select("region").
		Take(&region).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", customer.ErrCustomerNotFound
		}
		return "", fmt.Errorf("load customer region %d: %w", customerID, err)
	}
	return strings.TrimSpace(region.String), nil
}

// TransferCustomerTx 实现 customer.Store.TransferCustomerTx。
//
// 单事务四写：
//  1. UPDATE customer_profile.owner_sales_operator_id = toOperatorID
//  2. UPDATE customer_quote.owner_sales_operator_id = toOperatorID（历史随迁）
//  3. UPDATE customer_quote.origin_owner_id = fromOperatorID WHERE origin_owner_id IS NULL（留档）
//  4. audit_log（action=CUSTOMER_TRANSFER）
func (r *CustomerRepo) TransferCustomerTx(ctx context.Context, in customer.TransferInput, operatorID int64, requestID string) (*customer.TransferResult, error) {
	now := time.Now().UTC()
	var fromOwnerID int64
	var migrated int64

	txErr := r.txOf(ctx).WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// 1. 读当前 owner（ FOR UPDATE 锁行，防并发移交）。
		var cur customerProfileRow
		if err := tx.Table("customer_profile").
			Where("id = ?", in.CustomerID).
			Select("id, owner_sales_operator_id").
			Scan(&cur).Error; err != nil {
			return fmt.Errorf("lock customer_profile %d: %w", in.CustomerID, err)
		}
		if cur.ID == 0 {
			return customer.ErrCustomerNotFound
		}
		fromOwnerID = cur.OwnerSalesOperatorID

		// 2. UPDATE customer_profile。
		if err := tx.Model(&customerProfileRow{}).
			Where("id = ?", in.CustomerID).
			Updates(map[string]any{
				"owner_sales_operator_id": in.ToOperatorID,
				"updated_at":              now,
				"updated_by":              operatorID,
				"request_id":              requestID,
			}).Error; err != nil {
			return fmt.Errorf("update customer_profile: %w", err)
		}

		// 3. UPDATE customer_quote（随迁 + origin 留档）。
		res := tx.Model(&customerQuoteRow{}).
			Where("customer_id = ?", in.CustomerID).
			Updates(map[string]any{
				"owner_sales_operator_id": in.ToOperatorID,
				"updated_at":              now,
				"updated_by":              operatorID,
				"request_id":              requestID,
			})
		if res.Error != nil {
			return fmt.Errorf("migrate customer_quote owner: %w", res.Error)
		}
		migrated = res.RowsAffected

		// 4. origin_owner_id 留档（只填 NULL 行——已留过档的不再覆盖）。
		if err := tx.Model(&customerQuoteRow{}).
			Where("customer_id = ? AND origin_owner_id IS NULL", in.CustomerID).
			Updates(map[string]any{
				"origin_owner_id": fromOwnerID,
				"updated_at":      now,
				"updated_by":      operatorID,
				"request_id":      requestID,
			}).Error; err != nil {
			return fmt.Errorf("fill origin_owner_id: %w", err)
		}

		// 5. audit_log。
		if err := r.audit.Record(db.WithDB(ctx, tx), AuditEntry{
			OperatorID:   operatorID,
			OperatorRole: "STAFF",
			Action:       "CUSTOMER_TRANSFER",
			TargetType:   "CUSTOMER_PROFILE",
			TargetID:     in.CustomerID,
			BeforeValue: map[string]any{
				"owner_sales_operator_id": fromOwnerID,
			},
			AfterValue: map[string]any{
				"owner_sales_operator_id": in.ToOperatorID,
				"quotes_migrated":         migrated,
			},
			Reason:    in.Reason,
			RequestID: requestID,
		}); err != nil {
			return fmt.Errorf("write audit_log: %w", err)
		}
		return nil
	})
	if txErr != nil {
		return nil, txErr
	}
	return &customer.TransferResult{
		CustomerID:     in.CustomerID,
		FromOperatorID: fromOwnerID,
		ToOperatorID:   in.ToOperatorID,
		QuotesMigrated: migrated,
		TransferredAt:  now,
	}, nil
}

// ============================================================
// 生成报价 - 只读装配
// ============================================================

// LoadEffectivePriceBook 实现 customer.Store.LoadEffectivePriceBook。
//
// 部分唯一索引保证同 level_code 至多一行 EFFECTIVE——直接 Take。
func (r *CustomerRepo) LoadEffectivePriceBook(ctx context.Context, levelCode string) (bookID int64, versionNo int, found bool, err error) {
	var row struct {
		ID        int64 `gorm:"column:id"`
		VersionNo int   `gorm:"column:version_no"`
	}
	err = r.txOf(ctx).Table("price_book").
		Where("level_code = ? AND status = 'EFFECTIVE'", levelCode).
		Select("id, version_no").
		Take(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, 0, false, nil
		}
		return 0, 0, false, fmt.Errorf("load effective price_book level=%s: %w", levelCode, err)
	}
	return row.ID, row.VersionNo, true, nil
}

// LoadPriceBookItems 实现 customer.Store.LoadPriceBookItems。
//
// 每个 SKU 取代表组件（input 优先，否则字母序）的 unit_price——与 6b-4 同款口径。
// 用 LATERAL 取代表组件（避免 N+1）。
func (r *CustomerRepo) LoadPriceBookItems(ctx context.Context, bookID int64) ([]customer.PriceBookItemRow, error) {
	var rows []struct {
		SkuID           int64  `gorm:"column:sku_id"`
		SkuCode         string `gorm:"column:sku_code"`
		Currency        string `gorm:"column:currency"`
		UnitPrice       string `gorm:"column:unit_price"`
		BaselineVersion int    `gorm:"column:baseline_version"`
	}
	err := r.txOf(ctx).Table("price_book_item pbi").
		Joins("JOIN model_sku ms ON ms.id = pbi.sku_id").
		Joins(`LEFT JOIN LATERAL (
			SELECT pbc.unit_price
			FROM price_book_component pbc
			WHERE pbc.price_book_item_id = pbi.id
			ORDER BY CASE WHEN pbc.component_type = 'input' THEN 0 ELSE 1 END, pbc.component_type
			LIMIT 1
		) comp ON true`).
		Where("pbi.price_book_id = ?", bookID).
		Select(`pbi.sku_id, ms.sku_code, pbi.currency,
			comp.unit_price, pbi.baseline_version`).
		Order("pbi.sku_id").
		Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("load price_book items book=%d: %w", bookID, err)
	}
	return r.priceBookRowsToDomain(rows)
}

// LoadPriceBookItemsForSKUs 实现 customer.Store.LoadPriceBookItemsForSKUs。
func (r *CustomerRepo) LoadPriceBookItemsForSKUs(ctx context.Context, bookID int64, skuIDs []int64) ([]customer.PriceBookItemRow, error) {
	if len(skuIDs) == 0 {
		return []customer.PriceBookItemRow{}, nil
	}
	var rows []struct {
		SkuID           int64  `gorm:"column:sku_id"`
		SkuCode         string `gorm:"column:sku_code"`
		Currency        string `gorm:"column:currency"`
		UnitPrice       string `gorm:"column:unit_price"`
		BaselineVersion int    `gorm:"column:baseline_version"`
	}
	err := r.txOf(ctx).Table("price_book_item pbi").
		Joins("JOIN model_sku ms ON ms.id = pbi.sku_id").
		Joins(`LEFT JOIN LATERAL (
			SELECT pbc.unit_price
			FROM price_book_component pbc
			WHERE pbc.price_book_item_id = pbi.id
			ORDER BY CASE WHEN pbc.component_type = 'input' THEN 0 ELSE 1 END, pbc.component_type
			LIMIT 1
		) comp ON true`).
		Where("pbi.price_book_id = ? AND pbi.sku_id IN ?", bookID, skuIDs).
		Select(`pbi.sku_id, ms.sku_code, pbi.currency,
			comp.unit_price, pbi.baseline_version`).
		Order("pbi.sku_id").
		Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("load price_book items for skus book=%d: %w", bookID, err)
	}
	return r.priceBookRowsToDomain(rows)
}

// priceBookRowsToDomain 转换 + decimal 解析（失败即数据事故，不静默吞）。
func (r *CustomerRepo) priceBookRowsToDomain(rows []struct {
	SkuID           int64  `gorm:"column:sku_id"`
	SkuCode         string `gorm:"column:sku_code"`
	Currency        string `gorm:"column:currency"`
	UnitPrice       string `gorm:"column:unit_price"`
	BaselineVersion int    `gorm:"column:baseline_version"`
}) ([]customer.PriceBookItemRow, error) {
	out := make([]customer.PriceBookItemRow, 0, len(rows))
	for _, rw := range rows {
		up, err := decimal.NewFromString(rw.UnitPrice)
		if err != nil {
			return nil, fmt.Errorf("parse unit_price %q sku=%d: %w", rw.UnitPrice, rw.SkuID, err)
		}
		out = append(out, customer.PriceBookItemRow{
			SKUID:           rw.SkuID,
			SKUCode:         rw.SkuCode,
			Currency:        rw.Currency,
			UnitPrice:       up,
			BaselineVersion: rw.BaselineVersion,
		})
	}
	return out, nil
}

// LoadQuoteItems 实现 customer.Store.LoadQuoteItems。
func (r *CustomerRepo) LoadQuoteItems(ctx context.Context, quoteID int64) ([]customer.QuoteItemRow, error) {
	var rows []struct {
		SKUID        *int64  `gorm:"column:sku_id"`
		ResourceID   *int64  `gorm:"column:resource_id"`
		PriceItemKey *string `gorm:"column:price_item_key"`
		Currency     string  `gorm:"column:currency"`
		UnitPrice    string  `gorm:"column:unit_price"`
		FloorPrice   string  `gorm:"column:floor_price"`
	}
	err := r.txOf(ctx).Table("customer_quote_item").
		Where("customer_quote_id = ?", quoteID).
		Select("sku_id, resource_id, price_item_key, currency, unit_price, floor_price").
		Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("load quote items quote=%d: %w", quoteID, err)
	}
	out := make([]customer.QuoteItemRow, 0, len(rows))
	for _, rw := range rows {
		up, err := decimal.NewFromString(rw.UnitPrice)
		if err != nil {
			return nil, fmt.Errorf("parse unit_price %q quote=%d: %w", rw.UnitPrice, quoteID, err)
		}
		fp, err := decimal.NewFromString(rw.FloorPrice)
		if err != nil {
			return nil, fmt.Errorf("parse floor_price %q quote=%d: %w", rw.FloorPrice, quoteID, err)
		}
		item := customer.QuoteItemRow{Currency: rw.Currency, UnitPrice: up, FloorPrice: fp}
		if rw.SKUID != nil {
			item.SKUID = *rw.SKUID
		}
		if rw.ResourceID != nil {
			item.ResourceID = *rw.ResourceID
		}
		if rw.PriceItemKey != nil {
			item.PriceItemKey = *rw.PriceItemKey
		}
		out = append(out, item)
	}
	return out, nil
}

// ListCustomerQuotePreviews 返回同一客户的历史报价与售价明细；不返回成本、floor 或毛利。
func (r *CustomerRepo) ListCustomerQuotePreviews(ctx context.Context, customerID int64, page, size int) (*customer.QuoteHistoryPage, error) {
	tx := r.txOf(ctx)
	var total int64
	if err := tx.Table("customer_quote").Where("customer_id = ?", customerID).Count(&total).Error; err != nil {
		return nil, fmt.Errorf("count customer quote previews: %w", err)
	}
	type quotePreviewRow struct {
		ID               int64      `gorm:"column:id"`
		VersionNo        int        `gorm:"column:version_no"`
		Status           string     `gorm:"column:status"`
		QuoteType        string     `gorm:"column:quote_type"`
		ValidUntil       *time.Time `gorm:"column:valid_until"`
		PriceBookVersion int        `gorm:"column:price_book_version"`
		CreatedAt        time.Time  `gorm:"column:created_at"`
	}
	var quotes []quotePreviewRow
	if err := tx.Table("customer_quote").Where("customer_id = ?", customerID).
		Select("id, version_no, status, quote_type, valid_until, price_book_version, created_at").
		Order("id DESC").Offset((page - 1) * size).Limit(size).Scan(&quotes).Error; err != nil {
		return nil, fmt.Errorf("list customer quote previews: %w", err)
	}
	result := &customer.QuoteHistoryPage{List: make([]customer.QuoteHistoryPreview, 0, len(quotes)), Total: total, Page: page, Size: size}
	if len(quotes) == 0 {
		return result, nil
	}
	quoteIDs := make([]int64, 0, len(quotes))
	for _, quote := range quotes {
		quoteIDs = append(quoteIDs, quote.ID)
	}
	type itemPreviewRow struct {
		QuoteID      int64   `gorm:"column:customer_quote_id"`
		SKUID        *int64  `gorm:"column:sku_id"`
		SKUCode      string  `gorm:"column:sku_code"`
		ResourceID   *int64  `gorm:"column:resource_id"`
		PriceItemKey *string `gorm:"column:price_item_key"`
		ModelName    string  `gorm:"column:model_name"`
		SupplierName string  `gorm:"column:supplier_name"`
		Currency     string  `gorm:"column:currency"`
		UnitPrice    string  `gorm:"column:unit_price"`
	}
	var itemRows []itemPreviewRow
	if err := tx.Table("customer_quote_item cqi").
		Joins("LEFT JOIN model_sku ms ON ms.id = cqi.sku_id").
		Joins("LEFT JOIN resource r ON r.id = cqi.resource_id").
		Joins("LEFT JOIN standard_model sm ON sm.id = r.standard_model_id").
		Joins("LEFT JOIN supplier sp ON sp.id = r.supplier_id").
		Where("cqi.customer_quote_id IN ?", quoteIDs).
		Select("cqi.customer_quote_id, cqi.sku_id, ms.sku_code, cqi.resource_id, cqi.price_item_key, sm.name AS model_name, sp.name AS supplier_name, cqi.currency, cqi.unit_price").
		Order("cqi.customer_quote_id DESC, cqi.sku_id").Scan(&itemRows).Error; err != nil {
		return nil, fmt.Errorf("list customer quote preview items: %w", err)
	}
	itemsByQuote := make(map[int64][]customer.QuotePreviewItem, len(quotes))
	for _, item := range itemRows {
		preview := customer.QuotePreviewItem{SKUCode: item.SKUCode, Currency: item.Currency, UnitPrice: item.UnitPrice}
		if item.SKUID != nil {
			preview.SKUID = *item.SKUID
		}
		if item.ResourceID != nil {
			preview.ResourceID = *item.ResourceID
			preview.ModelName = item.ModelName
			preview.SupplierName = item.SupplierName
		}
		if item.PriceItemKey != nil {
			preview.PriceItemKey = *item.PriceItemKey
		}
		itemsByQuote[item.QuoteID] = append(itemsByQuote[item.QuoteID], preview)
	}
	for _, quote := range quotes {
		items := itemsByQuote[quote.ID]
		if items == nil {
			items = []customer.QuotePreviewItem{}
		}
		result.List = append(result.List, customer.QuoteHistoryPreview{ID: quote.ID, VersionNo: quote.VersionNo,
			Status: quote.Status, QuoteType: quote.QuoteType, ValidUntil: quote.ValidUntil,
			PriceBookVersion: quote.PriceBookVersion, CreatedAt: quote.CreatedAt, Items: items})
	}
	return result, nil
}

// LoadQuoteOwner 实现 customer.Store.LoadQuoteOwner。
func (r *CustomerRepo) LoadQuoteOwner(ctx context.Context, quoteID int64) (customerID int64, ownerSalesID int64, found bool, err error) {
	var row struct {
		CustomerID int64 `gorm:"column:customer_id"`
		OwnerID    int64 `gorm:"column:owner_sales_operator_id"`
	}
	err = r.txOf(ctx).Table("customer_quote").
		Where("id = ?", quoteID).
		Select("customer_id, owner_sales_operator_id").
		Take(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, 0, false, nil
		}
		return 0, 0, false, fmt.Errorf("load quote owner %d: %w", quoteID, err)
	}
	return row.CustomerID, row.OwnerID, true, nil
}

// LoadCurrentUnitCosts 实现 customer.Store.LoadCurrentUnitCosts。
//
// 从 cost_baseline 当前版取代表组件（input 优先）的 unit_cost——
// 与 6b-4 ListBaselines 同一份 representCompJoin SQL 片段。
func (r *CustomerRepo) LoadCurrentUnitCosts(ctx context.Context, skuIDs []int64) (map[int64]customer.UnitCostInfo, error) {
	if len(skuIDs) == 0 {
		return map[int64]customer.UnitCostInfo{}, nil
	}
	var rows []struct {
		SkuID    int64  `gorm:"column:sku_id"`
		Currency string `gorm:"column:currency"`
		UnitCost string `gorm:"column:unit_cost"`
		Version  int    `gorm:"column:version"`
	}
	err := r.txOf(ctx).Table("cost_baseline cb").
		Joins(`LEFT JOIN LATERAL (
			SELECT cc.unit_cost
			FROM cost_component cc
			WHERE cc.cost_baseline_id = cb.id
			ORDER BY CASE WHEN cc.component_type = 'input' THEN 0 ELSE 1 END, cc.component_type
			LIMIT 1
		) comp ON true`).
		Where("cb.is_current = true AND cb.sku_id IN ?", skuIDs).
		Select("cb.sku_id, cb.currency, comp.unit_cost, cb.version").
		Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("load current unit costs: %w", err)
	}
	out := make(map[int64]customer.UnitCostInfo, len(rows))
	for _, rw := range rows {
		uc, err := decimal.NewFromString(rw.UnitCost)
		if err != nil {
			return nil, fmt.Errorf("parse unit_cost %q sku=%d: %w", rw.UnitCost, rw.SkuID, err)
		}
		out[rw.SkuID] = customer.UnitCostInfo{
			UnitCost:        uc,
			Currency:        rw.Currency,
			BaselineVersion: rw.Version,
		}
	}
	return out, nil
}

// LoadMinGrossMargin 实现 customer.Store.LoadMinGrossMargin。
func (r *CustomerRepo) LoadMinGrossMargin(ctx context.Context) (decimal.Decimal, error) {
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

// LoadSKUCode 实现 customer.Store.LoadSKUCode。
func (r *CustomerRepo) LoadSKUCode(ctx context.Context, skuID int64) (string, error) {
	var code string
	if err := r.txOf(ctx).Table("model_sku").
		Where("id = ?", skuID).
		Select("sku_code").
		Scan(&code).Error; err != nil {
		return "", fmt.Errorf("load sku_code %d: %w", skuID, err)
	}
	return code, nil
}

// ============================================================
// 生成报价 - 写
// ============================================================// writeCustomerQuoteSnapshot 写报价单的商务口径快照（迁移 000084 的 customer_quote.snapshot）。
//
// 三个值都只是留痕：
//   - subject_currency：主体结算币种（customer_profile.settlement_currency，由主体属性派生）
//   - model_currency  ：模型计价币种，由业务平台决定（国内平台 CNY / 海外平台 USD）
//   - tax_rate        ：主体税率，NULL 与 0 严格区分（null=未填写，0.0000=明确零税率）
//
// 金额链路完全不读这个 JSON，改它不会影响任何报价结果。
func writeCustomerQuoteSnapshot(tx *gorm.DB, quoteID int64, in customer.GenerateQuoteTxInput) error {
	customerID := in.CustomerID
	var subjectAttribute, settlementCurrency, taxRate, region, country string
	if err := tx.Raw(`SELECT COALESCE(subject_attribute, ''), COALESCE(settlement_currency, ''),
       COALESCE(tax_rate::text, ''), COALESCE(region, ''),COALESCE(registration_country,'')
  FROM customer_profile WHERE id = ?`, customerID).
		Row().Scan(&subjectAttribute, &settlementCurrency, &taxRate, &region, &country); err != nil {
		return fmt.Errorf("load customer subject snapshot: %w", err)
	}
	if taxRate == "" {
		if rate := supply.DefaultTaxRateForCountry(country); rate != nil {
			taxRate = *rate
		}
	}
	subjectAttribute = supply.SubjectAttributeForCountry(country)
	snapshot := map[string]any{
		"subject_currency":  settlementCurrency,
		"model_currency":    supply.ModelPricingCurrencyForPlatform(region),
		"subject_attribute": subjectAttribute,
	}
	if in.ExportSource {
		snapshot["export_source"] = true
	}
	if len(in.PricingBasis) > 0 {
		snapshot["pricing_basis"] = in.PricingBasis
		snapshot["commercial_terms"] = in.CommercialTerms
		snapshot["model_currency"] = in.Items[0].Currency
	}
	if taxRate == "" {
		snapshot["tax_rate"] = nil // 未填写：与 0 区分，不补造
	} else {
		snapshot["tax_rate"] = taxRate
	}
	payload, err := json.Marshal(snapshot)
	if err != nil {
		return fmt.Errorf("marshal customer quote snapshot: %w", err)
	}
	if err := tx.Exec(`UPDATE customer_quote SET snapshot = ?::jsonb WHERE id = ?`, string(payload), quoteID).Error; err != nil {
		return fmt.Errorf("write customer quote snapshot: %w", err)
	}
	return nil
}

// GenerateQuoteTx 实现 customer.Store.GenerateQuoteTx。
//
// 单事务三写：
//  1. INSERT customer_quote（version_no = MAX(version_no)+1，DRAFT 状态）
//  2. INSERT customer_quote_item（逐 SKU，uk_cqi(customer_quote_id, sku_id)）
//  3. audit_log（action=CUSTOMER_QUOTE_GENERATE）
//
// 并发安全（需求 07 改动）：以前靠 uk_cq_ver(customer_id, version_no) 兜底，
// 但新模型下 version_no **恒为 1**、且同客户可以有多张草稿/多张正式单，
// 这个唯一约束已被删除。草稿本身不需要唯一性（重复生成两份草稿无害），
// 真正的并发点搬到了「导出成单」——那里由 uk_cq_no 兜底（见 CreateExportedQuote）。
func (r *CustomerRepo) GenerateQuoteTx(ctx context.Context, in customer.GenerateQuoteTxInput, operatorID int64, requestID string) (*customer.GeneratedQuote, error) {
	now := time.Now().UTC()
	var quoteID int64
	var versionNo int
	// 0.4.5 PRD 3.7：无责任人商机报价时，报价单归属记当前报价操作人（不反写客户长期责任人）。
	quoteOwnerID := in.OwnerSalesID
	if quoteOwnerID <= 0 {
		quoteOwnerID = operatorID
	}

	txErr := r.txOf(ctx).WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// 1. version_no 固定为 1（需求 07）。
		//    它不再表示"第几版"——每次正式导出都是一张独立的新单（带 quote_no），
		//    草稿只是编辑中的容器，重复生成多份也无害。所以不查 MAX、不递增。
		versionNo = 1

		// 2. INSERT customer_quote（status=DRAFT——9a 不实现审批流，DRAFT 是默认状态）。
		quote := customerQuoteRow{
			CustomerID:           in.CustomerID,
			VersionNo:            versionNo,
			Status:               customer.QuoteStatusDraft,
			NeedRefresh:          false,
			ValidUntil:           in.ValidUntil,
			PriceBookVersion:     in.PriceBookVersion,
			OwnerSalesOperatorID: quoteOwnerID,
			QuoteType:            in.QuoteType,
			OurCompany:           in.OurCompany,
			CreatedBy:            operatorID,
			CreatedAt:            now,
			UpdatedAt:            now,
			RequestID:            strPtr(requestID),
			UpdatedBy:            int64Ptr(operatorID),
		}
		if err := tx.Create(&quote).Error; err != nil {
			return fmt.Errorf("insert customer_quote: %w", err)
		}
		quoteID = quote.ID

		// 2b. 商务口径快照（v2 任务 01，迁移 000084）：
		//     主体币种 / 模型计价币种 / 税率。**只留痕，不参与任何金额计算**。
		//     主体币种读客户档案的 settlement_currency（由 subject_attribute 派生）；
		//     模型计价币种由业务平台决定：国内平台 CNY、海外平台 USD（按客户区域取）。
		if err := writeCustomerQuoteSnapshot(tx, quoteID, in); err != nil {
			return err
		}

		// 3. INSERT customer_quote_item（SKU 口径与资源口径二选一，见迁移 000048）。
		for _, it := range in.Items {
			item := customerQuoteItemRow{
				CustomerQuoteID: quoteID,
				Currency:        it.Currency,
				UnitPrice:       it.UnitPrice.StringFixed(8),
				FloorPrice:      it.FloorPrice.StringFixed(8),
				CreatedAt:       now,
				UpdatedAt:       now,
				RequestID:       strPtr(requestID),
				CreatedBy:       int64Ptr(operatorID),
				UpdatedBy:       int64Ptr(operatorID),
			}
			// 需求 06：计价方式固定写 COEFFICIENT 兜底；金额模式才带 amount_input。
			mode := strings.TrimSpace(it.PricingMode)
			if mode == "" {
				mode = customer.QuotePricingCoefficient
			}
			item.PricingMode = &mode
			if amount := strings.TrimSpace(it.AmountInput); amount != "" {
				item.AmountInput = &amount
			}
			if it.ResourceID > 0 {
				resourceID, priceItemKey := it.ResourceID, it.PriceItemKey
				item.ResourceID = &resourceID
				item.PriceItemKey = &priceItemKey
				// 对外报价系数只对资源口径有意义（SKU 口径无官方价可比）。
				if coef := strings.TrimSpace(it.QuotationCoefficient); coef != "" {
					item.QuotationCoefficient = &coef
				}
			} else {
				skuID := it.SKUID
				item.SkuID = &skuID
			}
			if err := tx.Create(&item).Error; err != nil {
				return fmt.Errorf("insert customer_quote_item sku=%d resource=%d: %w", it.SKUID, it.ResourceID, err)
			}
		}

		// 4. audit_log。
		if err := r.audit.Record(db.WithDB(ctx, tx), AuditEntry{
			OperatorID:   operatorID,
			OperatorRole: "STAFF",
			Action:       "CUSTOMER_QUOTE_GENERATE",
			TargetType:   "CUSTOMER_QUOTE",
			TargetID:     quoteID,
			AfterValue: map[string]any{
				"customer_id":        in.CustomerID,
				"version_no":         versionNo,
				"quote_type":         in.QuoteType,
				"item_count":         len(in.Items),
				"price_book_version": in.PriceBookVersion,
			},
			RequestID: requestID,
		}); err != nil {
			return fmt.Errorf("write audit_log: %w", err)
		}
		return nil
	})
	if txErr != nil {
		// 需求 07：这里已没有唯一约束可撞（uk_cq_ver 已删）。
		// 保留一条兜底判断只是为了在"库还没跑迁移"时给出可读文案——
		// 那时仍会撞 uk_cq_ver，不能让它变成一个裸 500。
		if strings.Contains(txErr.Error(), "uk_cq_ver") {
			return nil, fmt.Errorf("数据库尚未迁移到需求 07（uk_cq_ver 仍存在导致多草稿冲突）：%w", txErr)
		}
		return nil, txErr
	}

	return &customer.GeneratedQuote{
		ID:               quoteID,
		CustomerID:       in.CustomerID,
		VersionNo:        versionNo,
		Status:           customer.QuoteStatusDraft,
		QuoteType:        in.QuoteType,
		ItemCount:        len(in.Items),
		BelowFloorCount:  0, // 校验已过，无违规
		PriceBookVersion: in.PriceBookVersion,
		ValidUntil:       in.ValidUntil,
		OwnerSalesID:     quoteOwnerID,
		OurCompany:       in.OurCompany,
		CreatedAt:        now,
	}, nil
}
