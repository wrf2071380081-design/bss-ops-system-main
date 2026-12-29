package supplypg

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"model_bss/internal/infra/db"

	"github.com/jackc/pgx/v5/pgconn"

	"model_bss/internal/domain/customer"
	"model_bss/internal/domain/subject"
	"model_bss/internal/infra/subjectpg"
)

// 客户创建与基础档案的仓储（G4-B1）。
//
// 事务纪律：`legal_subject` 与 `customer_profile` 必须在同一个事务里落库。
// 只有 profile 成功、审计也写成功，才提交；任何一步失败整体回滚，
// **绝不留下「主体表多一条、客户档案没建出来」的孤儿主体**——那会让重名判断永久误命中，
// 而且没有入口能清理。集成测试 TestCustomerRegistryStoreCreateRollsBackOnProfileFailure 专门咬住这点。

// CustomerRegistryStore 客户创建/档案仓储。
type CustomerRegistryStore struct {
	db     *sql.DB
	schema string
	// dedupe 是主体查重（v2 任务 02）：与供应商侧共用同一实现，两个池互不干扰。
	dedupe *subjectpg.Checker
}

// 编译期断言。
var _ customer.CustomerRegistryStore = (*CustomerRegistryStore)(nil)

// NewCustomerRegistryStore 构造。
func NewCustomerRegistryStore(db *sql.DB, schema string) (*CustomerRegistryStore, error) {
	if db == nil || !modelSchemaName.MatchString(schema) {
		return nil, mappingError("customer registry store")
	}
	store := &CustomerRegistryStore{db: db, schema: schema}
	store.dedupe = subjectpg.NewChecker(subjectpg.Tables{
		Supplier:        store.table("supplier"),
		CustomerProfile: store.table("customer_profile"),
		LegalSubject:    store.table("legal_subject"),
	})
	return store, nil
}

func (s *CustomerRegistryStore) table(name string) string { return s.schema + "." + name }

// mapCustomerRegistryError 把 PG 错误翻译成领域错误。
//
// 23505 按约束名区分：只有 USCC 唯一索引是可预期的用户错误（同一张营业执照不能建两个客户主体），
// 其它唯一冲突（uk_customer_subject 等）说明是内部逻辑问题，不伪装成用户错误。
// 23503 只可能是 sales 归属写错（customer_profile_owner_sales_operator_id_fkey）——
// 这条映射同时也让「事务回滚」路径有明确文案。
func mapCustomerRegistryError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return customer.ErrCustomerProfileNotFound
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505":
			if pgErr.ConstraintName == "uk_subject_uscc" {
				return customer.ErrCustomerUSCCDuplicate
			}
			return err
		case "23503":
			if pgErr.ConstraintName == "customer_profile_owner_sales_operator_id_fkey" {
				return customer.ErrCustomerOwnerNotFound
			}
			return err
		case "23514":
			// CHECK 约束（region / subject_attribute / contract_status 枚举）：说明上层校验漏了，
			// 按参数非法上报，文案指向真正违规的那一列。
			if pgErr.ConstraintName == "ck_customer_subject_attribute" {
				return customer.ErrCustomerSubjectAttributeInvalid
			}
			return customer.ErrCustomerRegionInvalid
		case "42703", "42P01", "42804", "42846", "42883":
			return customer.ErrCustomerCreateUnavailable
		}
	}
	return err
}

// CreateCustomer 单事务创建主体 + 客户档案 + 审计。
func (s *CustomerRegistryStore) CreateCustomer(ctx context.Context, in customer.CreateCustomerRecord) (*customer.CustomerProfile, error) {
	if outer := db.FromContext(ctx); outer != nil {
		if tx, ok := outer.Statement.ConnPool.(*sql.Tx); ok {
			return s.createInTx(ctx, tx, in)
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, mapCustomerRegistryError(err)
	}
	defer func() { _ = tx.Rollback() }()

	profile, err := s.createInTx(ctx, tx, in)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, mapCustomerRegistryError(err)
	}
	return profile, nil
}

func (s *CustomerRegistryStore) createInTx(ctx context.Context, tx *sql.Tx, in customer.CreateCustomerRecord) (*customer.CustomerProfile, error) {
	// 1) 池内查重（名称 + 企业注册编号），与供应商侧共用 subjectpg.CheckUnique。
	//    只和「已经是客户」的主体比：同一家公司既做供应商又做客户是允许的，
	//    拿 supplier 池来挡会让合法客户建不出来，提示文案也对不上。
	//
	//    【为什么是应用层而不是唯一索引】
	//    库里已有历史重复数据，直接建表达式唯一索引会让迁移失败；产品口径是
	//    「历史重复原样保留、不合并」。所以正确性靠：
	//      a) 同事务内查重（本调用）；
	//      b) 命中时对候选行 FOR UPDATE；
	//      c) 对 (池, 归一化名称/编号) 取 xact advisory 锁，关掉「并发新建同名」的窗口。
	//    冲突返回 *subject.DedupError（含候选），由 API 翻成 400 + candidates。
	var regNo string
	if in.USCC != nil {
		regNo = *in.USCC
	}
	if err := s.dedupe.CheckUnique(ctx, tx, subject.PoolCustomer, in.LegalName, regNo, ""); err != nil {
		return nil, err
	}

	// 2) 主体。
	//    verification_status 直接 VERIFIED：人工录入的客户已核对营业执照，
	//    落 PENDING 会让后续开通流程卡在「主体未核验」而无人可推进。
	subjectQuery := fmt.Sprintf(`
INSERT INTO %s (subject_type, legal_name, uscc, verification_status, request_id, created_by)
VALUES ($1, $2, $3, $4, NULLIF($5, ''), $6)
RETURNING id`, s.table("legal_subject"))
	var subjectID int64
	if err := tx.QueryRowContext(ctx, subjectQuery,
		in.SubjectType, in.LegalName, nullableRegistryText(in.USCC), in.VerificationStatus, in.RequestID, in.OperatorID,
	).Scan(&subjectID); err != nil {
		return nil, mapCustomerRegistryError(err)
	}

	// 3) 客户档案。
	//    subject_attribute / settlement_currency 由上层按 region 派生，这里只落库。
	//
	//    需求 11 的三点差异：
	//      · region 可空（NULL = 未记录）——所以用 NULLIF 把空串转成 NULL；
	//        用 '' 会撞 ck_customer_region（只允许 CN/OVERSEAS）；
	//      · established 显式写 FALSE：列默认是 TRUE（迁移要对存量客户保真），
	//        建档不写就会把每条新商机都当成"已合作"；
	//      · 不再写 first_region：列还在，只是这个入口不再产生值。
	profileQuery := fmt.Sprintf(`
INSERT INTO %s (subject_id, registration_country, region, subject_attribute, settlement_currency, tax_rate, owner_sales_operator_id,
                payment_type, billing_cycle, request_id, created_by, updated_by, contact_name, remark, internal_remark, established)
VALUES ($1, NULLIF($2,''), NULLIF($3,''), NULLIF($4,''), $5, $6::numeric, NULLIF($7, 0), $8, $9, NULLIF($10, ''), $11, $11, NULLIF($12, ''), NULLIF($13, ''), NULLIF($14, ''), FALSE)
RETURNING id, credit_limit::text, credit_used::text, status, contract_status, created_at, updated_at`,
		s.table("customer_profile"))
	profile := customer.CustomerProfile{
		SubjectID:            subjectID,
		LegalName:            in.LegalName,
		SubjectType:          in.SubjectType,
		RegistrationCountry:  in.RegistrationCountry,
		Region:               in.Region,
		SubjectAttribute:     in.SubjectAttribute,
		SettlementCurrency:   in.SettlementCurrency,
		SettleCurrency:       in.SettlementCurrency,
		OwnerSalesOperatorID: in.OwnerSalesOperatorID,
		PaymentType:          in.PaymentType,
		BillingCycle:         in.BillingCycle,
		ContactName:          in.ContactName,
		Remark:               in.Remark,
		InternalRemark:       in.InternalRemark,
	}
	if in.USCC != nil {
		profile.USCC = *in.USCC
	}
	if in.TaxRate != nil {
		profile.TaxRate = *in.TaxRate
	}
	if err := tx.QueryRowContext(ctx, profileQuery,
		subjectID, in.RegistrationCountry, in.Region, in.SubjectAttribute, in.SettlementCurrency, nullableRegistryText(in.TaxRate),
		in.OwnerSalesOperatorID, in.PaymentType, in.BillingCycle, in.RequestID, in.OperatorID,
		in.ContactName, in.Remark, in.InternalRemark,
	).Scan(&profile.ID, &profile.CreditLimit, &profile.CreditUsed, &profile.Status,
		&profile.ContractStatus, &profile.CreatedAt, &profile.UpdatedAt); err != nil {
		return nil, mapCustomerRegistryError(err)
	}

	// 4) 审计（红线：状态变更必须留痕；before 为 null，after 记关键字段快照）。
	snapshot := map[string]any{
		"legal_name":              profile.LegalName,
		"internal_remark":         profile.InternalRemark,
		"registration_country":    profile.RegistrationCountry,
		"subject_id":              subjectID,
		"subject_type":            profile.SubjectType,
		"uscc":                    profile.USCC,
		"region":                  profile.Region,
		"subject_attribute":       profile.SubjectAttribute,
		"settlement_currency":     profile.SettlementCurrency,
		"tax_rate":                profile.TaxRate,
		"owner_sales_operator_id": profile.OwnerSalesOperatorID,
		"payment_type":            profile.PaymentType,
		"billing_cycle":           profile.BillingCycle,
		"verification_status":     in.VerificationStatus,
	}
	after, err := json.Marshal(snapshot)
	if err != nil {
		return nil, err
	}
	auditQuery := fmt.Sprintf(`
INSERT INTO %s (entity_type, entity_id, action, operator_id, operator_name_snapshot,
                "before", "after", reason, request_id, created_at)
VALUES ('customer_profile', $1, 'CREATE', $2,
        (SELECT name FROM %s WHERE id = $2), NULL, $3::jsonb, NULLIF($4, ''), NULLIF($5, ''), now())`,
		s.table("operation_log"), s.table("internal_staff"))
	if _, err := tx.ExecContext(ctx, auditQuery, profile.ID, in.OperatorID, string(after), in.Reason, in.RequestID); err != nil {
		return nil, mapCustomerRegistryError(err)
	}

	// 责任人姓名回填（商机建档无责任人时跳过查询）。
	if in.OwnerSalesOperatorID > 0 {
		ownerQuery := fmt.Sprintf(`SELECT name FROM %s WHERE id = $1`, s.table("internal_staff"))
		if err := tx.QueryRowContext(ctx, ownerQuery, in.OwnerSalesOperatorID).Scan(&profile.OwnerSalesName); err != nil {
			profile.OwnerSalesName = ""
		}
	}

	return &profile, nil
}

// GetCustomerProfile 读客户基础档案。
//
// 可见性口径：客户对所有内部角色可见（2026-12-11「看全开」），inScope 恒 true。
// 保留 (found, inScope) 二返回值只为不改上层签名；写权限另有判定。
func (s *CustomerRegistryStore) GetCustomerProfile(ctx context.Context, customerID int64, scope customer.OwnerScope) (*customer.CustomerProfile, bool, bool, error) {
	query := fmt.Sprintf(`
SELECT cp.id, cp.subject_id, ls.legal_name, COALESCE(ls.uscc, ''), ls.subject_type,
       COALESCE(cp.registration_country, ''), COALESCE(cp.region, ''), COALESCE(cp.subject_attribute, ''), COALESCE(cp.settlement_currency, ''), COALESCE(cp.tax_rate::text, ''),
       -- 与客户列表同一口径：按 CONTRACT 节点推导，而不是读静态列。
       COALESCE((
         SELECT CASE
                  WHEN count(*) FILTER (WHERE n.status IN ('IN_PROGRESS','WAITING_PREDECESSOR')) > 0 THEN '办理中'
                  WHEN count(*) FILTER (WHERE n.status = 'COMPLETED') > 0 THEN '已归档'
                  ELSE '暂无'
                END
           FROM onboarding_flow f
           JOIN onboarding_node n ON n.flow_id = f.id AND n.node_key = 'CONTRACT' AND n.enabled
          WHERE f.kind = 'CUSTOMER' AND f.owner_id = cp.id
       ), '暂无'),
       COALESCE(cp.owner_sales_operator_id, 0), COALESCE(st.name, ''), COALESCE(cp.owner_assigned_by_admin, false), cp.payment_type, cp.billing_cycle,
       cp.credit_limit::text, cp.credit_used::text, cp.status, cp.established, cp.created_at, cp.updated_at,
       COALESCE(cp.contact_name, ''), COALESCE(cp.contact_title, ''), COALESCE(cp.contact_phone, ''), COALESCE(cp.contact_email, ''),
       COALESCE(cp.gateway_username, ''), COALESCE(cp.remark, ''), COALESCE(cp.internal_remark, '')
  FROM %s cp
  JOIN %s ls ON ls.id = cp.subject_id
  LEFT JOIN %s st ON st.id = cp.owner_sales_operator_id
 WHERE cp.id = $1`, s.table("customer_profile"), s.table("legal_subject"), s.table("internal_staff"))

	var profile customer.CustomerProfile
	err := s.db.QueryRowContext(ctx, query, customerID).Scan(
		&profile.ID, &profile.SubjectID, &profile.LegalName, &profile.USCC, &profile.SubjectType,
		&profile.RegistrationCountry, &profile.Region, &profile.SubjectAttribute, &profile.SettlementCurrency, &profile.TaxRate, &profile.ContractStatus,
		&profile.OwnerSalesOperatorID, &profile.OwnerSalesName, &profile.OwnerAssignedByAdmin, &profile.PaymentType, &profile.BillingCycle,
		&profile.CreditLimit, &profile.CreditUsed, &profile.Status, &profile.Established, &profile.CreatedAt, &profile.UpdatedAt,
		&profile.ContactName, &profile.ContactTitle, &profile.ContactPhone, &profile.ContactEmail,
		&profile.GatewayUsername, &profile.Remark, &profile.InternalRemark,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, false, false, nil
		}
		return nil, false, false, mapCustomerRegistryError(err)
	}
	// 2026-12-11 起读侧全开：客户对所有内部角色可见，这里只回「存在」。
	// 能不能改由 domain 的 CanWriteOwner 判，别把这个返回值当写权限用。
	inScope := true
	_ = scope
	// v2 契约名别名：库里叫 settlement_currency，对外同时给 settle_currency。
	profile.SettleCurrency = profile.SettlementCurrency
	return &profile, true, inScope, nil
}

// UpdateCustomerProfile persists the profile and its audit entry atomically.
func (s *CustomerRegistryStore) UpdateCustomerProfile(ctx context.Context, in customer.UpdateCustomerProfileRecord) error {
	if s == nil || s.db == nil {
		return customer.ErrCustomerCreateUnavailable
	}
	if in.CustomerID <= 0 {
		return customer.ErrCustomerProfileNotFound
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	query := fmt.Sprintf(`UPDATE %s
   SET contact_name=$2, contact_title=$3, contact_phone=$4, contact_email=$5, gateway_username=$6, remark=$7, internal_remark=$8,
       registration_country=CASE WHEN $9::text IS NULL THEN registration_country ELSE NULLIF($9,'') END,
       region=COALESCE(NULLIF(region,''),NULLIF($10,'')),
       tax_rate=CASE WHEN $13::text IS NULL THEN tax_rate ELSE NULLIF($13,'')::numeric END,
       updated_at=now(), updated_by=$11, request_id=$12
 WHERE id=$1
 RETURNING registration_country,tax_rate::text`, s.table("customer_profile"))
	var registrationCountry, registeredTax *string
	err = tx.QueryRowContext(ctx, query, in.CustomerID, in.ContactName, in.ContactTitle, in.ContactPhone, in.ContactEmail,
		in.GatewayUsername, in.Remark, in.InternalRemark, in.RegistrationCountry, in.InitialBusinessRegion, in.OperatorID, in.RequestID, in.RegisteredTaxRate).Scan(&registrationCountry, &registeredTax)
	if errors.Is(err, sql.ErrNoRows) {
		return customer.ErrCustomerProfileNotFound
	}
	if err != nil {
		return mapCustomerRegistryError(err)
	}
	after := fmt.Sprintf(`{"contact_name":%s,"contact_title":%s,"contact_phone":%s,"contact_email":%s,"gateway_username":%s,"remark":%s,"internal_remark":%s,"registration_country":%s,"tax_rate":%s}`,
		jsonText(in.ContactName), jsonText(in.ContactTitle), jsonText(in.ContactPhone), jsonText(in.ContactEmail),
		jsonText(in.GatewayUsername), jsonText(in.Remark), jsonText(in.InternalRemark), jsonText(registrationCountry), jsonText(registeredTax))
	logQuery := fmt.Sprintf(`INSERT INTO %s (entity_type, entity_id, action, operator_id, operator_name_snapshot, reason, after, request_id)
SELECT 'customer_profile', $1, 'UPDATE', $2, COALESCE(st.name, ''), $3, $4::jsonb, $5
  FROM (SELECT 1) seed LEFT JOIN %s st ON st.id = $2`, s.table("operation_log"), s.table("internal_staff"))
	if _, err := tx.ExecContext(ctx, logQuery, in.CustomerID, in.OperatorID, in.Reason, after, in.RequestID); err != nil {
		return mapCustomerRegistryError(err)
	}
	return tx.Commit()
}

// UpdateCustomerTaxRate 只改税率，并把「谁 / 什么时候 / 改成什么 / 为什么」写进 operation_log。
//
// 留痕返回值取自这条 operation_log（维护人姓名快照 + 写入时间），
// 不去读 customer_profile.updated_at —— 那次更新可能来自别处的资料修改，会张冠李戴。
func (s *CustomerRegistryStore) UpdateCustomerTaxRate(ctx context.Context, in customer.UpdateTaxRateRecord) (*customer.TaxRateMeta, error) {
	if s == nil || s.db == nil {
		return nil, customer.ErrCustomerCreateUnavailable
	}
	if in.CustomerID <= 0 {
		return nil, customer.ErrCustomerProfileNotFound
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, mapCustomerRegistryError(err)
	}
	defer func() { _ = tx.Rollback() }()

	var before sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT tax_rate::text FROM `+s.table("customer_profile")+` WHERE id=$1`, in.CustomerID).Scan(&before); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, customer.ErrCustomerProfileNotFound
		}
		return nil, mapCustomerRegistryError(err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE `+s.table("customer_profile")+` SET tax_rate=$2::numeric, updated_at=now(), updated_by=$3, request_id=$4 WHERE id=$1`,
		in.CustomerID, in.TaxRate, in.OperatorID, in.RequestID); err != nil {
		return nil, mapCustomerRegistryError(err)
	}
	beforeJSON := "null"
	if before.Valid {
		beforeJSON = fmt.Sprintf(`{"tax_rate":%q}`, before.String)
	}
	afterJSON := fmt.Sprintf(`{"tax_rate":%s}`, jsonText(in.TaxRate))
	var meta customer.TaxRateMeta
	logQuery := fmt.Sprintf(`INSERT INTO %s (entity_type, entity_id, action, operator_id, operator_name_snapshot, "before", "after", reason, request_id)
VALUES ('customer_profile', $1, 'UPDATE_TAX_RATE', $2, COALESCE((SELECT name FROM %s WHERE id=$2), ''), $3::jsonb, $4::jsonb, $5, $6)
RETURNING operator_name_snapshot, created_at`, s.table("operation_log"), s.table("internal_staff"))
	if err := tx.QueryRowContext(ctx, logQuery, in.CustomerID, in.OperatorID, beforeJSON, afterJSON, in.Note, in.RequestID).Scan(&meta.By, &meta.At); err != nil {
		return nil, mapCustomerRegistryError(err)
	}
	if err := tx.Commit(); err != nil {
		return nil, mapCustomerRegistryError(err)
	}
	meta.At = meta.At.UTC()
	return &meta, nil
}

// ChangeCustomerOwner 超级管理员指定或更换客户长期责任人（0.4.5 PRD 3.8）。
// 仅更新 customer_profile.owner_sales_operator_id 与 owner_assigned_by_admin=true，
// 绝不修改已分派的在办任务（onboarding_node / customer_quote）。
func (s *CustomerRegistryStore) ChangeCustomerOwner(ctx context.Context, customerID, newOwnerStaffID, operatorID int64, requestID, reason string) (*customer.ChangeCustomerOwnerResult, error) {
	if s == nil || s.db == nil {
		return nil, customer.ErrCustomerCreateUnavailable
	}
	if customerID <= 0 {
		return nil, customer.ErrCustomerProfileNotFound
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, mapCustomerRegistryError(err)
	}
	defer func() { _ = tx.Rollback() }()

	var oldOwnerID sql.NullInt64
	var oldOwnerName string
	if err := tx.QueryRowContext(ctx, fmt.Sprintf(`
SELECT cp.owner_sales_operator_id, COALESCE(st.name, '')
  FROM %s cp
  LEFT JOIN %s st ON st.id = cp.owner_sales_operator_id
 WHERE cp.id = $1
 FOR UPDATE OF cp`, s.table("customer_profile"), s.table("internal_staff")), customerID).Scan(&oldOwnerID, &oldOwnerName); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, customer.ErrCustomerProfileNotFound
		}
		return nil, mapCustomerRegistryError(err)
	}

	var newOwnerName string
	if err := tx.QueryRowContext(ctx, fmt.Sprintf(`
SELECT name FROM %s WHERE id = $1 AND status = 'ACTIVE'`, s.table("internal_staff")), newOwnerStaffID).Scan(&newOwnerName); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, customer.ErrCustomerOwnerNotFound
		}
		return nil, mapCustomerRegistryError(err)
	}

	if oldOwnerID.Valid && oldOwnerID.Int64 == newOwnerStaffID {
		return nil, customer.ErrCustomerOwnerSame
	}

	if _, err := tx.ExecContext(ctx, fmt.Sprintf(`
UPDATE %s
   SET owner_sales_operator_id = $2,
       owner_assigned_by_admin = true,
       updated_at = now(),
       updated_by = $3,
       request_id = NULLIF($4, '')
 WHERE id = $1`, s.table("customer_profile")), customerID, newOwnerStaffID, operatorID, requestID); err != nil {
		return nil, mapCustomerRegistryError(err)
	}

	var beforeVal any = map[string]any{"owner_staff_id": nil, "owner_name": ""}
	if oldOwnerID.Valid {
		beforeVal = map[string]any{"owner_staff_id": oldOwnerID.Int64, "owner_name": oldOwnerName}
	}
	beforeRaw, _ := json.Marshal(beforeVal)
	afterRaw, _ := json.Marshal(map[string]any{"owner_staff_id": newOwnerStaffID, "owner_name": newOwnerName, "assigned_by_admin": true})

	res := &customer.ChangeCustomerOwnerResult{
		OwnerStaffID: newOwnerStaffID,
		OwnerName:    newOwnerName,
	}
	if err := tx.QueryRowContext(ctx, fmt.Sprintf(`
INSERT INTO %s (entity_type, entity_id, action, operator_id, operator_name_snapshot, "before", "after", reason, request_id, created_at)
VALUES ('customer_profile', $1, 'CHANGE_OWNER', $2, COALESCE((SELECT name FROM %s WHERE id = $2), ''), $3::jsonb, $4::jsonb, $5, NULLIF($6, ''), now())
RETURNING operator_name_snapshot, created_at`, s.table("operation_log"), s.table("internal_staff")),
		customerID, operatorID, string(beforeRaw), string(afterRaw), reason, requestID).Scan(&res.ChangedBy, &res.ChangedAt); err != nil {
		return nil, mapCustomerRegistryError(err)
	}
	if err := tx.Commit(); err != nil {
		return nil, mapCustomerRegistryError(err)
	}
	res.ChangedAt = res.ChangedAt.UTC()
	return res, nil
}

// jsonText 把可空字符串转成 JSON 字面量（nil → null）。
func jsonText(value *string) string {
	if value == nil {
		return "null"
	}
	raw, err := json.Marshal(*value)
	if err != nil {
		return "null"
	}
	return string(raw)
}

// nullableString 把 *string 转成 SQL 友好参数（nil → NULL）。
func nullableRegistryText(value *string) any {
	if value == nil {
		return nil
	}
	return *value
}
