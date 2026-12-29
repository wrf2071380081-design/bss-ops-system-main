// Package auth 中的 model.go：登录 / 会话 / 权限包的领域结构定义。
package auth

import "time"

// Account 是 account 表的最小查询模型（登录校验用）。
type Account struct {
	ID                 int64
	PortalType         string // INTERNAL/SUPPLIER/CUSTOMER
	OwnerType          string // STAFF/OPERATOR/SUPPLIER
	OwnerID            int64
	LoginID            string
	Phone              string
	Email              string
	PasswordHash       string
	MustChangePassword bool
	Status             string // ACTIVE/SUSPENDED
	// 主体级状态（登录时一次读出，用于 423 判定）：
	// supplier: qual_status/status；customer: credit_status/status；internal: 无
	SubjectStatus  string // NORMAL/WARNING/FROZEN/...
	SubjectFlag    string // QUAL / CREDIT / ACCOUNT / ""（无）
	SupplierName   string
	SupplierRegion string
	LastLoginAt    *time.Time
}

// AccountSecurityView 是供应商门户「账号安全」的只读视图。
type AccountSecurityView struct {
	AccountID          int64  `json:"account_id"`
	Phone              string `json:"phone"`
	Email              string `json:"email"`
	HasPassword        bool   `json:"has_password"`
	MustChangePassword bool   `json:"must_change_password"`
	AuthMethodCount    int    `json:"auth_method_count"`
}

// IsSubjectFrozen 判定主体是否冻结：账号停用、供应商资质冻结、客户信用冻结。
// 返回 true 时登录接口应返回 423 ErrSubjectFrozen。
func (a *Account) IsSubjectFrozen() bool {
	if a.Status == "SUSPENDED" {
		return true
	}
	switch a.SubjectFlag {
	case "QUAL", "CREDIT":
		return a.SubjectStatus == "FROZEN"
	}
	return false
}

// RoleRow 是 role 表的最小模型（权限包装配用）。
type RoleRow struct {
	ID           int64
	Code         string
	Name         string   // 角色显示名（领导 / 员工 / 模型运营…），仅用于前端展示
	FieldMask    []string // field_mask 的 hide 列表展开后的 jsonb
	IsFunctional bool
}

// RoleGranted 表示一个用户被授予的角色（含角色详情）。
type RoleGranted struct {
	Role RoleRow
}

// OrgNode 是 org_unit 表的最小模型（负责人路径计算用）。
type OrgNode struct {
	ID   int64
	Path string
}

// StaffRow 是 internal_staff 的最小模型。
type StaffRow struct {
	ID                 int64
	OrgUnitID          int64
	Name               string
	CanApproveSupplier bool
	// CanApproveCustomerQuote 客户报价审批权（迁移 000066）：超管/领导 true。
	// 与 M9:A 权限点分开：销售也持 M9:A，但报价审批只由管理岗处理。
	CanApproveCustomerQuote bool
}

// Snapshot 是 role_snapshot 权限包快照（login_session.role_snapshot jsonb）。
// JSON 字段名与设计文档 §3 权限包结构完全一致。
type Snapshot struct {
	AccountID    int64  `json:"account_id"`
	PortalType   string `json:"portal_type"`
	OperatorType string `json:"operator_type"` // STAFF / SUPPLIER / CUSTOMER
	OperatorID   int64  `json:"operator_id"`
	StaffID      int64  `json:"staff_id,omitempty"`  // operator_type=STAFF 时
	MyOrgID      int64  `json:"my_org_id,omitempty"` // operator_type=STAFF 时
	// CanApproveSupplier 供应商审批权（2026-10-21）：领导 true，普通员工 false。
	CanApproveSupplier bool `json:"can_approve_supplier"`
	// CanApproveCustomerQuote 客户报价审批权（000066）：超管/领导 true。
	CanApproveCustomerQuote bool       `json:"can_approve_customer_quote"`
	StaffName               string     `json:"staff_name,omitempty"` // 内部人员姓名（顶栏展示用）
	SupplierName            string     `json:"supplier_name,omitempty"`
	SupplierRegion          string     `json:"supplier_region,omitempty"`
	MustChangePassword      bool       `json:"must_change_password"`
	Roles                   []RoleSnap `json:"roles"`
	Perms                   []string   `json:"perms"`
}

// RoleSnap 是快照内的单个角色信息。
type RoleSnap struct {
	Code         string   `json:"code"`
	Name         string   `json:"name,omitempty"`
	IsFunctional bool     `json:"is_functional"`
	FieldMask    []string `json:"field_mask,omitempty"`
}

// Session 是 login_session 表的最小模型（写入用）。
type Session struct {
	ID           int64
	AccountID    int64
	TokenHash    string
	PortalType   string
	ClientType   string
	OperatorType string
	OperatorID   int64
	RoleSnapshot Snapshot
	ExpiresAt    time.Time
	Revoked      bool
}

// SupplierAuthRow 供应商手机号登录所需的最小信息。
type SupplierAuthRow struct {
	ID     int64
	Name   string
	Region string
	Phone  string
	Status string
}

// SupplierProofFile 是开户时已落盘的一份企业证明文件。
type SupplierProofFile struct {
	Name    string
	FileRef string
}

// SupplierRegisterInput 供应商开户入参（门户自主注册与内部代开户共用）。
type SupplierRegisterInput struct {
	Phone               string
	Code                string
	Password            string // 自主注册由用户设置；内部代开户由服务端生成
	PasswordHash        string // 服务层计算好的 bcrypt 哈希（不接受外部传入）
	MustChangePassword  bool   // 内部代开户为 true，自主注册为 false
	CompanyName         string
	RegistrationCountry string // ISO 3166-1 alpha-2（必填）
	DeploymentNode      string // CN / OVERSEAS（必填，开户后锁定）
	// SubjectAttribute 由 RegistrationCountry 自动派生（CN→DOMESTIC，其余→OVERSEAS）。
	SubjectAttribute string
	// Region 历史标记，由 SubjectAttribute 派生，保持与既有逻辑一致。
	Region           string
	CreditCode       string // 企业注册编号（必填，全域查重）
	Contact          string // 联系人姓名（必填）
	ContactTitle     string // 联系人职务（选填）
	InternalRemark   string // 内部备注名（仅内部代开户选填，门户不可见）
	Proofs           []SupplierProofFile
	LicenseName      string // 历史兼容字段
	AuthConfirmed    bool   // 内部代开户授权确认
	AuthOperatorID   int64  // 内部代开户经办人 internal_staff.id
	AuthOperatorName string // 内部代开户经办人姓名
}

// InternalSupplierOnboardResult 是内部代开户成功响应（初始密码仅此处一次性返回）。
type InternalSupplierOnboardResult struct {
	SupplierID          int64
	AccountID           int64
	Name                string
	RegistrationCountry string
	RegistrationNo      string
	DeploymentNode      string
	SubjectAttribute    string
	SettlementCurrency  string
	TaxRate             *string
	InternalRemark      string
	Contact             string
	ContactTitle        string
	LoginID             string
	Phone               string
	InitialPassword     string
	MustChangePassword  bool
	AuthConfirmed       bool
	AuthOperatorID      int64
	AuthOperatorName    string
	AuthConfirmedAt     time.Time
}

// LoginRequest 是 POST /api/{portal}/auth/login 的请求体。
type LoginRequest struct {
	LoginID  string `json:"login_id"`
	Password string `json:"password"`
}

// LoginResult 是登录接口的成功载荷（token 明文只在此出现一次）。
type LoginResult struct {
	Token    string   `json:"token"`
	Snapshot Snapshot `json:"snapshot"`
}
