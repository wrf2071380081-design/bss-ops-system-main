// Package repo 提供数据访问实现。本文件实现鉴权相关的仓储：
// auth.Store（登录/权限包装配）与 auth.SessionReader（中间件校验会话）。
//
// 仅覆盖鉴权所需的最小列集；业务表的完整模型由各功能模块在后续阶段补充。
package repo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"model_bss/internal/domain/auth"
	"model_bss/internal/domain/subject"
	"model_bss/internal/domain/supply"
	"model_bss/internal/infra/subjectpg"
)

// supplierDedupe 返回自助注册用的主体查重器。
//
// 表名不带 schema 前缀：repo 层统一走连接的 search_path（与其它 GORM 查询一致）。
func supplierDedupe() *subjectpg.Checker {
	return subjectpg.NewChecker(subjectpg.Tables{
		Supplier:        "supplier",
		CustomerProfile: "customer_profile",
		LegalSubject:    "legal_subject",
	})
}

// ---------------- GORM 行模型（最小列集） ----------------

type accountRow struct {
	ID                 int64 `gorm:"primaryKey"`
	PortalType         string
	OwnerType          string
	OwnerID            int64
	LoginID            string
	Phone              *string
	Email              *string
	PasswordHash       string
	MustChangePassword bool
	Status             string
	CreatedAt          time.Time
	UpdatedAt          time.Time
}

func toDomainAccount(row accountRow) *auth.Account {
	return &auth.Account{
		ID:                 row.ID,
		PortalType:         row.PortalType,
		OwnerType:          row.OwnerType,
		OwnerID:            row.OwnerID,
		LoginID:            row.LoginID,
		Phone:              derefString(row.Phone),
		Email:              derefString(row.Email),
		PasswordHash:       row.PasswordHash,
		MustChangePassword: row.MustChangePassword,
		Status:             row.Status,
	}
}

func (accountRow) TableName() string { return "account" }

type staffRow struct {
	ID                      int64 `gorm:"primaryKey"`
	OrgUnitID               int64
	Name                    string
	CanApproveSupplier      bool
	CanApproveCustomerQuote bool
}

func (staffRow) TableName() string { return "internal_staff" }

type orgUnitRow struct {
	ID            int64 `gorm:"primaryKey"`
	ParentID      *int64
	Path          string
	LeaderStaffID *int64
}

func (orgUnitRow) TableName() string { return "org_unit" }

type roleRow struct {
	ID           int64 `gorm:"primaryKey"`
	Code         string
	Name         string
	FieldMask    []byte
	IsFunctional bool
}

func (roleRow) TableName() string { return "role" }

type loginSessionRow struct {
	ID           int64 `gorm:"primaryKey"`
	AccountID    int64
	TokenHash    string
	PortalType   string
	ClientType   string
	OperatorType string
	OperatorID   int64
	RoleSnapshot []byte
	ExpiresAt    time.Time
	Revoked      bool
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

func (loginSessionRow) TableName() string { return "login_session" }

// fieldMaskDoc 对应 role.field_mask 的 jsonb 结构：{"hide":["cost","margin"]}。
type fieldMaskDoc struct {
	Hide []string `json:"hide"`
}

// ---------------- AuthRepo ----------------

// AuthRepo 是鉴权相关查询的 GORM 实现。
type AuthRepo struct {
	db *gorm.DB
}

// NewAuthRepo 构造鉴权仓储。
func NewAuthRepo(db *gorm.DB) *AuthRepo { return &AuthRepo{db: db} }

// 编译期确认接口实现。
var (
	_ auth.Store         = (*AuthRepo)(nil)
	_ auth.SessionReader = (*AuthRepo)(nil)
)

// FindAccountByLogin 按 portal_type + (login_id / phone / email) 定位账号，并附带主体冻结状态。
func (r *AuthRepo) FindAccountByLogin(ctx context.Context, portal, loginID string) (*auth.Account, error) {
	var row accountRow
	err := r.db.WithContext(ctx).
		Where("portal_type = ? AND (login_id = ? OR phone = ? OR lower(email) = lower(?))", portal, loginID, loginID, loginID).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("take account: %w", err)
	}

	acct := toDomainAccount(row)

	// 主体级状态：供应商看 qual_status，客户看 credit_status（§3.1 登录校验）
	switch portal {
	case "SUPPLIER":
		if row.OwnerType == "SUPPLIER" {
			var sup struct {
				Name   string
				Region string
				Status string
			}
			err := r.db.WithContext(ctx).
				Table("supplier").
				Select("name, region, status").
				Where("id = ?", row.OwnerID).
				Take(&sup).Error
			if err == nil {
				acct.SupplierName = sup.Name
				acct.SupplierRegion = sup.Region
				if sup.Status == "FROZEN" {
					acct.SubjectFlag = "QUAL"
					acct.SubjectStatus = "FROZEN"
				} else if sup.Status != "" && sup.Status != "ACTIVE" {
					acct.Status = sup.Status
				}
			} else if !errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, fmt.Errorf("load supplier: %w", err)
			}
		} else {
			var p struct {
				QualStatus string
				Status     string
			}
			err := r.db.WithContext(ctx).
				Table("subject_operator AS o").
				Select("p.qual_status AS qual_status, p.status AS status").
				Joins("JOIN supplier_profile p ON p.subject_id = o.subject_id").
				Where("o.id = ?", row.OwnerID).
				Take(&p).Error
			if err == nil {
				acct.SubjectFlag = "QUAL"
				acct.SubjectStatus = p.QualStatus
				if p.Status != "" && p.Status != "ACTIVE" {
					acct.Status = p.Status // 档案停用等同账号停用
				}
			} else if !errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, fmt.Errorf("load supplier profile: %w", err)
			}
		}
	case "CUSTOMER":
		var p struct {
			CreditStatus string
			Status       string
		}
		err := r.db.WithContext(ctx).
			Table("subject_operator AS o").
			Select("p.credit_status AS credit_status, p.status AS status").
			Joins("JOIN customer_profile p ON p.subject_id = o.subject_id").
			Where("o.id = ?", row.OwnerID).
			Take(&p).Error
		if err == nil {
			acct.SubjectFlag = "CREDIT"
			acct.SubjectStatus = p.CreditStatus
			if p.Status != "" && p.Status != "ACTIVE" {
				acct.Status = p.Status
			}
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("load customer profile: %w", err)
		}
	}

	return acct, nil
}

// ListRolesByOperator 返回操作员持有的角色。
// 外部门户（SUPPLIER/CUSTOMER）不参与 M1–M12 权限点矩阵，返回空集合是预期行为。
func (r *AuthRepo) ListRolesByOperator(ctx context.Context, operatorType string, operatorID int64) ([]auth.RoleGranted, error) {
	if operatorType != "STAFF" {
		return nil, nil
	}

	var rows []roleRow
	err := r.db.WithContext(ctx).
		Table("role_grant AS g").
		Select("r.id, r.code, r.name, r.field_mask, r.is_functional").
		Joins("JOIN role r ON r.id = g.role_id").
		Where("g.staff_id = ? AND (g.expires_at IS NULL OR g.expires_at > now())", operatorID).
		Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list roles: %w", err)
	}

	out := make([]auth.RoleGranted, 0, len(rows))
	for _, row := range rows {
		out = append(out, auth.RoleGranted{Role: auth.RoleRow{
			ID:           row.ID,
			Code:         row.Code,
			Name:         row.Name,
			FieldMask:    parseFieldMask(row.FieldMask),
			IsFunctional: row.IsFunctional,
		}})
	}
	return out, nil
}

// parseFieldMask 解析 role.field_mask 的 jsonb：{"hide":[...]}；非法/空返回 nil。
func parseFieldMask(raw []byte) []string {
	if len(raw) == 0 {
		return nil
	}
	var doc fieldMaskDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil
	}
	return doc.Hide
}

// ListPermPointsByRole 返回角色的全部权限点（形如 "M4:A"）。
func (r *AuthRepo) ListPermPointsByRole(ctx context.Context, roleID int64) ([]string, error) {
	var points []string
	err := r.db.WithContext(ctx).
		Table("role_permission AS rp").
		Select("p.module_code || ':' || p.action_code").
		Joins("JOIN permission_point p ON p.id = rp.permission_point_id").
		Where("rp.role_id = ?", roleID).
		Scan(&points).Error
	if err != nil {
		return nil, fmt.Errorf("list role perms: %w", err)
	}
	return points, nil
}

// ListOrgNodesByLeader 返回该员工作为负责人的全部组织节点。
func (r *AuthRepo) ListOrgNodesByLeader(ctx context.Context, staffID int64) ([]auth.OrgNode, error) {
	var rows []orgUnitRow
	err := r.db.WithContext(ctx).
		Where("leader_staff_id = ?", staffID).
		Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list leader nodes: %w", err)
	}
	out := make([]auth.OrgNode, 0, len(rows))
	for _, row := range rows {
		out = append(out, auth.OrgNode{ID: row.ID, Path: row.Path})
	}
	return out, nil
}

// FindStaff 返回员工的组织归属。
func (r *AuthRepo) FindStaff(ctx context.Context, staffID int64) (*auth.StaffRow, error) {
	var row staffRow
	err := r.db.WithContext(ctx).Take(&row, staffID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("take staff: %w", err)
	}
	return &auth.StaffRow{
		ID: row.ID, OrgUnitID: row.OrgUnitID, Name: row.Name,
		CanApproveSupplier:      row.CanApproveSupplier,
		CanApproveCustomerQuote: row.CanApproveCustomerQuote,
	}, nil
}

// CreateSession 落库会话（role_snapshot 以 jsonb 存入）。
func (r *AuthRepo) CreateSession(ctx context.Context, s *auth.Session) error {
	raw, err := json.Marshal(s.RoleSnapshot)
	if err != nil {
		return fmt.Errorf("marshal role snapshot: %w", err)
	}
	row := loginSessionRow{
		AccountID:    s.AccountID,
		TokenHash:    s.TokenHash,
		PortalType:   s.PortalType,
		ClientType:   s.ClientType,
		OperatorType: s.OperatorType,
		OperatorID:   s.OperatorID,
		RoleSnapshot: raw,
		ExpiresAt:    s.ExpiresAt,
	}
	if err := r.db.WithContext(ctx).Create(&row).Error; err != nil {
		return fmt.Errorf("insert login_session: %w", err)
	}
	s.ID = row.ID
	return nil
}

// RevokeSession 按 token_hash 吊销会话。
func (r *AuthRepo) RevokeSession(ctx context.Context, tokenHash string) error {
	err := r.db.WithContext(ctx).
		Model(&loginSessionRow{}).
		Where("token_hash = ?", tokenHash).
		Update("revoked", true).Error
	if err != nil {
		return fmt.Errorf("revoke session: %w", err)
	}
	return nil
}

// FindSessionByTokenHash 按 token_hash 取会话（鉴权中间件使用）。
func (r *AuthRepo) FindSessionByTokenHash(ctx context.Context, tokenHash string) (*auth.SessionView, error) {
	var row loginSessionRow
	err := r.db.WithContext(ctx).Where("token_hash = ?", tokenHash).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("take session: %w", err)
	}

	var snap auth.Snapshot
	if len(row.RoleSnapshot) > 0 {
		if err := json.Unmarshal(row.RoleSnapshot, &snap); err != nil {
			return nil, fmt.Errorf("unmarshal role snapshot: %w", err)
		}
	}
	return &auth.SessionView{
		ID:        row.ID,
		Revoked:   row.Revoked,
		ExpiresAt: row.ExpiresAt,
		Snapshot:  &snap,
	}, nil
}

// RefreshSessionExpiry 滑动续期：把 expires_at 更新为新值。
func (r *AuthRepo) RefreshSessionExpiry(ctx context.Context, sessionID int64, newExpiresAt time.Time) error {
	err := r.db.WithContext(ctx).
		Model(&loginSessionRow{}).
		Where("id = ?", sessionID).
		Update("expires_at", newExpiresAt).Error
	if err != nil {
		return fmt.Errorf("refresh session expiry: %w", err)
	}
	return nil
}

// AllPoints 返回 permission_point 表中的全部权限点，供 perm.ValidateInDB 启动校验。
func (r *AuthRepo) AllPoints() ([]string, error) {
	var points []string
	err := r.db.WithContext(context.Background()).
		Table("permission_point").
		Select("module_code || ':' || action_code").
		Scan(&points).Error
	if err != nil {
		return nil, fmt.Errorf("list permission points: %w", err)
	}
	return points, nil
}

// FindSupplierByPhone 按手机号定位供应商（新表 supplier）。
func (r *AuthRepo) FindSupplierByPhone(ctx context.Context, phone string) (*auth.SupplierAuthRow, error) {
	var row struct {
		ID     int64
		Name   string
		Region string
		Phone  string
		Status string
	}
	err := r.db.WithContext(ctx).Table("supplier").Where("phone = ?", phone).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("take supplier: %w", err)
	}
	return &auth.SupplierAuthRow{ID: row.ID, Name: row.Name, Region: row.Region, Phone: row.Phone, Status: row.Status}, nil
}

// FindAccountByOwner 按门户+归属定位账号（供应商手机号登录用）。
func (r *AuthRepo) FindAccountByOwner(ctx context.Context, portal, ownerType string, ownerID int64) (*auth.Account, error) {
	var row accountRow
	err := r.db.WithContext(ctx).
		Where("portal_type = ? AND owner_type = ? AND owner_id = ?", portal, ownerType, ownerID).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("take account by owner: %w", err)
	}
	return toDomainAccount(row), nil
}

// FindAccountByID 按 account.id 定位账号（账号安全 / 改密 / 换绑用）。
func (r *AuthRepo) FindAccountByID(ctx context.Context, accountID int64) (*auth.Account, error) {
	var row accountRow
	err := r.db.WithContext(ctx).Where("id = ?", accountID).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("take account by id: %w", err)
	}
	return toDomainAccount(row), nil
}

// UpdateAccountPassword 更新账号密码哈希，按需清零 must_change_password，并落操作留痕。
func (r *AuthRepo) UpdateAccountPassword(ctx context.Context, accountID int64, passwordHash string, clearMustChange bool, reason string) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row accountRow
		if err := tx.Where("id = ?", accountID).Take(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return auth.ErrBadCredentials
			}
			return err
		}
		now := time.Now().UTC().Truncate(time.Microsecond)
		updates := map[string]any{
			"password_hash": passwordHash,
			"updated_at":    now,
		}
		if clearMustChange {
			updates["must_change_password"] = false
		}
		if err := tx.Model(&accountRow{}).Where("id = ?", accountID).Updates(updates).Error; err != nil {
			return err
		}
		if row.PortalType == "SUPPLIER" && row.OwnerType == "SUPPLIER" && row.OwnerID > 0 {
			var contact string
			_ = tx.Table("supplier").Select("COALESCE(contact, '')").Where("id = ?", row.OwnerID).Scan(&contact).Error
			operator := strings.TrimSpace(contact)
			if operator == "" {
				operator = row.LoginID
			}
			action := "CHANGE_PASSWORD"
			logReason := reason
			if strings.HasPrefix(reason, "RESET_PASSWORD:") {
				action = "RESET_PASSWORD"
				logReason = strings.TrimPrefix(reason, "RESET_PASSWORD:")
			}
			if err := tx.Exec(
				`INSERT INTO operation_log (entity_type, entity_id, action, operator_name_snapshot, reason, request_id, created_at)
				 VALUES ('supplier_account', ?, ?, ?, ?, ?, ?)`,
				row.OwnerID, action, operator, logReason, uuid.NewString(), now,
			).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

// UpdateAccountPhone 换绑供应商手机号：单事务查重并同步更新 account 与 supplier.phone，同时写操作留痕。
func (r *AuthRepo) UpdateAccountPhone(ctx context.Context, accountID int64, newPhone string) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row accountRow
		if err := tx.Where("id = ?", accountID).Take(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return auth.ErrBadCredentials
			}
			return err
		}
		var dup int64
		if err := tx.Table("account").
			Where("portal_type = ? AND id <> ? AND (phone = ? OR login_id = ?)", row.PortalType, accountID, newPhone, newPhone).
			Count(&dup).Error; err != nil {
			return err
		}
		if dup > 0 {
			return auth.ErrSupplierExists
		}
		oldPhone := derefString(row.Phone)
		if oldPhone == "" {
			oldPhone = row.LoginID
		}
		now := time.Now().UTC().Truncate(time.Microsecond)
		updates := map[string]any{
			"phone":      newPhone,
			"updated_at": now,
		}
		if row.LoginID == oldPhone {
			updates["login_id"] = newPhone
		}
		if err := tx.Model(&accountRow{}).Where("id = ?", accountID).Updates(updates).Error; err != nil {
			if isDuplicateKey(err) {
				return auth.ErrSupplierExists
			}
			return err
		}
		if row.PortalType == "SUPPLIER" && row.OwnerType == "SUPPLIER" && row.OwnerID > 0 {
			if err := tx.Table("supplier").Where("id = ?", row.OwnerID).Update("phone", newPhone).Error; err != nil {
				return err
			}
			var contact string
			_ = tx.Table("supplier").Select("COALESCE(contact, '')").Where("id = ?", row.OwnerID).Scan(&contact).Error
			operator := strings.TrimSpace(contact)
			if operator == "" {
				operator = newPhone
			}
			afterJSON, _ := json.Marshal(map[string]any{"old_phone": oldPhone, "new_phone": newPhone})
			if err := tx.Exec(
				`INSERT INTO operation_log (entity_type, entity_id, action, operator_name_snapshot, "after", reason, request_id, created_at)
				 VALUES ('supplier_account', ?, 'REBIND_PHONE', ?, ?::jsonb, ?, ?, ?)`,
				row.OwnerID, operator, string(afterJSON), "供应商更换绑定手机号", uuid.NewString(), now,
			).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

// CreateSupplierWithAccount 单事务创建供应商 + 登录账号 + 企业证明 + 建档流水（自主注册与内部代开户共用）。
func (r *AuthRepo) CreateSupplierWithAccount(ctx context.Context, in auth.SupplierRegisterInput) (*auth.Account, error) {
	var acct *auth.Account
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// 1) 手机号查重：同一供应商门户下，手机号不可重复绑定账号。
		var acctCount int64
		if err := tx.Table("account").
			Where("portal_type = 'SUPPLIER' AND (phone = ? OR login_id = ?)", in.Phone, in.Phone).
			Count(&acctCount).Error; err != nil {
			return err
		}
		if acctCount > 0 {
			return auth.ErrSupplierExists
		}
		// 2) 主体编号全域查重（0.4.5 需求 2.1：同码异名拒绝，同名不同码放行）。
		if err := supplierDedupe().CheckUnique(ctx, tx.Statement.ConnPool, subject.PoolSupplier, in.CompanyName, in.CreditCode, ""); err != nil {
			return err
		}
		// 时间戳在 Go 侧取一次并复用到行与流水：读取侧会逐微秒比对两者。
		now := time.Now().UTC().Truncate(time.Microsecond)

		country := supply.NormalizeRegistrationCountry(in.RegistrationCountry)
		if country == "" {
			return auth.ErrRegistrationCountryRequired
		}
		deploymentNode := supply.NormalizeDeploymentNode(in.DeploymentNode)
		if deploymentNode == "" {
			return auth.ErrDeploymentNodeRequired
		}
		attribute := supply.SubjectAttributeForCountry(country)
		settlementCurrency := supply.SettleCurrencyForAttribute(attribute)
		taxRate := supply.DefaultTaxRateForCountry(country)
		region := supply.RegionForAttribute(attribute)

		var (
			internalRemark  any
			authOperatorID  any
			authConfirmedAt any
			createdBy       any
		)
		if s := strings.TrimSpace(in.InternalRemark); s != "" {
			internalRemark = s
		}
		if in.AuthConfirmed && in.AuthOperatorID > 0 {
			authOperatorID = in.AuthOperatorID
			authConfirmedAt = now
			createdBy = in.AuthOperatorID
		}

		// 3) 写入 supplier 主表。
		var supplierID int64
		if err := tx.Raw(
			`INSERT INTO supplier (
				name, region, registration_no, registration_country, deployment_node, internal_remark,
				contact, contact_title, phone, status,
				subject_attribute, settlement_currency, tax_rate,
				auth_confirmed, auth_operator_id, auth_confirmed_at,
				created_by, updated_by, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'ACTIVE', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING id`,
			in.CompanyName, region, in.CreditCode, country, deploymentNode, internalRemark,
			in.Contact, in.ContactTitle, in.Phone,
			attribute, settlementCurrency, taxRate,
			in.AuthConfirmed, authOperatorID, authConfirmedAt,
			createdBy, createdBy, now, now,
		).Row().Scan(&supplierID); err != nil {
			if isDuplicateKey(err) {
				return auth.ErrSupplierExists
			}
			return err
		}

		// 4) 写入 account 表（含加密密码与首次改密标记）。
		var accountID int64
		if err := tx.Raw(
			`INSERT INTO account (
				portal_type, owner_type, owner_id, login_id, phone, password_hash, must_change_password, status, created_by, updated_by
			) VALUES ('SUPPLIER', 'SUPPLIER', ?, ?, ?, ?, ?, 'ACTIVE', ?, ?) RETURNING id`,
			supplierID, in.Phone, in.Phone, in.PasswordHash, in.MustChangePassword, createdBy, createdBy,
		).Scan(&accountID).Error; err != nil {
			if isDuplicateKey(err) {
				return auth.ErrSupplierExists
			}
			return err
		}

		// 5) 写入企业证明（至少一份，只增不删）。
		uploaderName := strings.TrimSpace(in.Contact)
		if in.AuthConfirmed && strings.TrimSpace(in.AuthOperatorName) != "" {
			uploaderName = strings.TrimSpace(in.AuthOperatorName)
		}
		for _, proof := range in.Proofs {
			if err := tx.Exec(
				`INSERT INTO supplier_qualification (supplier_id, name, file_ref, uploaded_at, created_by, uploaded_by_name)
				 VALUES (?, ?, ?, ?, ?, ?)`,
				supplierID, proof.Name, proof.FileRef, now, createdBy, uploaderName,
			).Error; err != nil {
				return err
			}
		}

		// 6) 写入 operation_log 建档快照（不含任何密码）。
		if err := appendSupplierCreateLog(tx, supplierID, in, region, settlementCurrency, attribute, taxRate, now); err != nil {
			return err
		}
		acct = &auth.Account{
			ID:           accountID,
			PortalType:   "SUPPLIER",
			OwnerType:    "SUPPLIER",
			OwnerID:      supplierID,
			LoginID:      in.Phone,
			PasswordHash: in.PasswordHash,
			Status:       "ACTIVE",
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return acct, nil
}

// appendSupplierCreateLog 写一条与 supplier 行逐字段对齐的建档快照。
func appendSupplierCreateLog(tx *gorm.DB, supplierID int64, in auth.SupplierRegisterInput, region, settlementCurrency, attribute string, taxRate *string, now time.Time) error {
	operator := strings.TrimSpace(in.Contact)
	reason := "供应商自主注册"
	var operatorID any
	if in.AuthConfirmed && in.AuthOperatorID > 0 {
		operatorID = in.AuthOperatorID
		if strings.TrimSpace(in.AuthOperatorName) != "" {
			operator = strings.TrimSpace(in.AuthOperatorName)
		}
		reason = "内部经授权新增供应商并开户"
	}
	if operator == "" {
		operator = in.Phone
	}
	after := map[string]any{
		"id": strconv.FormatInt(supplierID, 10),
		"data": map[string]any{
			"name":                 in.CompanyName,
			"region":               region,
			"registration_country": supply.NormalizeRegistrationCountry(in.RegistrationCountry),
			"internal_remark":      strings.TrimSpace(in.InternalRemark),
			"registration_no":      in.CreditCode,
			"contact":              in.Contact,
			"contact_title":        in.ContactTitle,
			"phone":                in.Phone,
			"tax_rate":             taxRate,
			"settlement_currency":  settlementCurrency,
			"subject_attribute":    attribute,
			"remark":               "",
		},
		"aliases":     []string{},
		"status":      "ACTIVE",
		"buyer_id":    "",
		"revision":    "1",
		"created_at":  now,
		"updated_at":  now,
		"established": false,
	}
	raw, err := json.Marshal(after)
	if err != nil {
		return err
	}
	return tx.Exec(
		`INSERT INTO operation_log (entity_type, entity_id, action, operator_id, operator_name_snapshot, "after", reason, request_id, created_at)
		 VALUES ('supplier', ?, 'CREATE', ?, ?, ?::jsonb, ?, ?, ?)`,
		supplierID, operatorID, operator, string(raw), reason, uuid.NewString(), now,
	).Error
}

func isDuplicateKey(err error) bool {
	return err != nil && strings.Contains(err.Error(), "duplicate key")
}
