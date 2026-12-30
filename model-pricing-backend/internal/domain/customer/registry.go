package customer

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"model_bss/internal/domain/supply"

	"github.com/shopspring/decimal"
)

// 客户创建与基础档案（G4-B1）。
//
// 背景：`customer_profile` / `legal_subject` 此前只有读路径（List / Transfer / 报价），
// 没有任何创建入口。G4 的「完整开通」需要先把客户建出来，否则流程没有对象可挂。
//
// 一条客户 = 两条记录，必须同事务：
//   - legal_subject(sid)      ：主体（名称 / USCC / 主体类型）
//   - customer_profile(id)    ：客户档案（区域 / 币种 / 税率 / 销售归属 / 账期）
//
// 为什么重名用「查询判重」而不是唯一索引（用户与 DBA 口径）：
// 库里已有种子与历史数据，legal_name 上直接加唯一索引会因历史重复数据让迁移失败；
// 而且重名判定是「忽略大小写 + 去首尾空格」的语义，普通唯一索引表达不了。
// 代价是并发下两个请求可能同时通过检查——这属于可接受的极小概率（人工建客户），
// 真要根治需要表达式唯一索引，本轮不做（不动既有表结构是硬要求）。

// 客户主体类型（legal_subject.subject_type）。
const (
	SubjectTypeCompany    = "COMPANY"
	SubjectTypeIndividual = "INDIVIDUAL"
)

// 人工创建的主体直接标记为已核验：这类客户是我们自己录入并核对过营业执照的，
// 不是供应商/客户自助注册，若落 PENDING 会让后续开通流程卡在「主体未核验」。
const verificationVerified = "VERIFIED"

var (
	ErrCustomerCreateUnavailable = errors.New("客户创建能力不可用")
	ErrCustomerNameRequired      = errors.New("请填写客户名称")
	ErrCustomerNameTooLong       = errors.New("客户名称不能超过 128 个字符")
	ErrCustomerSubjectType       = errors.New("主体类型只能是 COMPANY 或 INDIVIDUAL")
	// ErrCustomerIndividualUnsupported：v1 只支持企业主体。
	// 个人主体需要 mobile / real_name 才能落库（uk_subject_mobile 是按手机号建的唯一索引），
	// 当前入参没有这两个字段，宁可明确拒绝，也不要建出一个没有联系方式的半成品主体。
	ErrCustomerIndividualUnsupported      = errors.New("暂不支持个人客户，请按企业主体创建")
	ErrCustomerRegistrationNumberTooLong  = errors.New("企业注册编号最多 18 个字符")
	ErrCustomerUSCCInvalid                = errors.New("统一社会信用代码必须是 18 位大写字母或数字")
	ErrCustomerUSCCDuplicate              = errors.New("该统一社会信用代码已被其他主体占用")
	ErrCustomerRegistrationCountryInvalid = errors.New("请选择有效的注册国家或地区")
	ErrCustomerRegionInvalid              = errors.New("请选择国内或海外主体")
	ErrCustomerCurrencyInvalid            = errors.New("结算币种仅支持 CNY 或 USD")
	// v2 任务 01：商务主体属性（DOMESTIC/OVERSEAS）是权威字段，决定结算币种与初始税率。
	// 需求 10 起它**不再可写**：分类由注册地区派生，见 ErrCustomerSubjectAttributeDerived。
	ErrCustomerSubjectAttributeRequired = errors.New("请选择商务主体属性（国内/海外）")
	ErrCustomerSubjectAttributeInvalid  = errors.New("商务主体属性只能是 DOMESTIC 或 OVERSEAS")
	// ErrCustomerSubjectAttributeDerived：需求 10 —— 主体分类由 region 派生，不接受手填。
	// 传了与 region 不一致的属性和直接改属性的调用都落在这里，文案指向"改注册地区"。
	ErrCustomerSubjectAttributeDerived = errors.New("主体分类由注册地区派生，请修改注册地区")
	ErrCustomerCurrencyMismatch        = errors.New("结算币种与主体属性不一致：国内主体只能是 CNY，海外主体只能是 USD")
	ErrCustomerTaxRateInvalid          = errors.New("税率必须是 0 到 1 之间、最多 4 位小数的数字")
	ErrCustomerOwnerRequired           = errors.New("请选择归属销售")
	ErrCustomerOwnerNotFound           = errors.New("指定的归属销售不存在")
	ErrCustomerOwnerChangeForbidden    = errors.New("仅超级管理员可指定或更换客户责任人")
	ErrCustomerOwnerSame               = errors.New("新责任人与当前责任人相同")
	ErrCustomerPaymentType             = errors.New("结算方式只能是 PREPAID / MONTHLY / PAYG")
	ErrCustomerBillingCycle            = errors.New("账期天数必须在 1 到 365 之间")
	ErrCustomerNameDuplicate           = errors.New("该客户名称已存在")
	// 主体资料维护（原型「档案与办理 → 主体资料」）的字段级错误。
	ErrCustomerReasonRequired        = errors.New("请填写操作说明")
	ErrCustomerContactTooLong        = errors.New("联系人不能超过 64 个字符")
	ErrCustomerContactTitleTooLong   = errors.New("联系人职务不能超过 64 个字符")
	ErrCustomerContactPhoneTooLong   = errors.New("联系电话不能超过 32 个字符")
	ErrCustomerContactEmailTooLong   = errors.New("联系邮箱不能超过 128 个字符")
	ErrCustomerGatewayTooLong        = errors.New("网关用户名不能超过 128 个字符")
	ErrCustomerRemarkTooLong         = errors.New("备注不能超过 500 个字符")
	ErrCustomerInternalRemarkTooLong = errors.New("内部备注名不能超过 128 个字符")
	ErrCustomerProfileNotFound       = errors.New("客户不存在")
	// 税率独立维护（需求 10 §4.3）：说明必填，且要限长（操作记录里是原文展示）。
	ErrCustomerTaxNoteRequired = errors.New("请填写修改说明")
	ErrCustomerReasonTooLong   = errors.New("修改说明不能超过 200 个字符")
)

const (
	customerNameMaxLen   = 128
	billingCycleMin      = 1
	billingCycleMax      = 365
	defaultBillingCycle  = 30
	defaultPaymentType   = "PREPAID"
	defaultSubjectType   = SubjectTypeCompany
	supportedCurrencyCNY = "CNY"
	supportedCurrencyUSD = "USD"
	// 商务主体属性（迁移 000084）。一个主体只有一个属性，决定结算币种与初始税率。
	SubjectAttributeDomestic = "DOMESTIC"
	SubjectAttributeOverseas = "OVERSEAS"
)

var (
	usccPattern     = regexp.MustCompile(`^[0-9A-Z]{18}$`)
	currencyPattern = regexp.MustCompile(`^[A-Z]{3}$`)
)

// 结算方式（customer_profile.payment_type，000002 DDL：PREPAID/MONTHLY/PAYG）。
var customerPaymentTypes = map[string]bool{"PREPAID": true, "MONTHLY": true, "PAYG": true}

// 主体区域（000037 ck_customer_region）。
var customerRegions = map[string]bool{"CN": true, "OVERSEAS": true}

// SubjectAttributeOf 由注册地区派生主体分类（需求 10 §4.6，唯一实现处）。
//
//	CN       → DOMESTIC
//	OVERSEAS → OVERSEAS
//	其余     → ""（未知；前端显示「未知」，不推断）
//
// 只读派生，**不写库**：库里的 subject_attribute 保留历史值，
// 展示与判定一律用这个函数的结果（写库会让"分类"又变成第二个人可以手填的字段）。
func SubjectAttributeOf(region string) string {
	switch strings.ToUpper(strings.TrimSpace(region)) {
	case "CN":
		return SubjectAttributeDomestic
	case "OVERSEAS":
		return SubjectAttributeOverseas
	default:
		return ""
	}
}

// SettlementCurrencyOf 由注册地区派生结算币种。
//
// 需求 10 起「主体统一结算币种」不再是业务依据，但库里这一列还有 95 处引用
// （列表展示、报价快照等）。为了不让这些读路径读到空串，建档时仍按 region 写一个
// 派生值；它只作历史/展示用，**不再决定授信能不能登记**（那条硬校验已删除）。
func SettlementCurrencyOf(region string) string {
	switch strings.ToUpper(strings.TrimSpace(region)) {
	case "CN":
		return supportedCurrencyCNY
	case "OVERSEAS":
		return supportedCurrencyUSD
	default:
		return ""
	}
}

// CreateCustomerInput 是创建客户的入参。
//
// TaxRate 用字符串而不是 float：与本仓库「金额/比例一律字符串传输」的口径一致，
// 也避免 0.06 被 JSON float 转成 0.059999999999999998。
type CreateCustomerInput struct {
	LegalName           string `json:"legal_name"`
	SubjectType         string `json:"subject_type"`
	USCC                string `json:"uscc"`
	RegistrationCountry string `json:"registration_country"`
	Region              string `json:"region"`
	// SubjectAttribute 新建必填（DOMESTIC/OVERSEAS）。它决定 SettlementCurrency 与 Region，
	// 后两者由后端派生，前端传了不一致的值按参数错误拒绝。
	SubjectAttribute     string `json:"subject_attribute"`
	SettlementCurrency   string `json:"settlement_currency"`
	TaxRate              string `json:"tax_rate"`
	OwnerSalesOperatorID int64  `json:"owner_sales_operator_id"`
	// ContactName / Remark 对应原型「新增潜在客户」表单的联系人与备注。
	// 2026-12-01：客户管理页补「新增客户」入口（规则 38/48 要求），这两个字段随之可用。
	ContactName    string `json:"contact_name"`
	Remark         string `json:"remark"`
	InternalRemark string `json:"internal_remark"`
	PaymentType    string `json:"payment_type"`
	// BillingCycle 用指针：不传 → 默认 30；传 0 必须报错（0 天账期没有业务含义），
	// 普通 int 无法区分「没传」与「传了 0」。
	BillingCycle *int   `json:"billing_cycle"`
	Reason       string `json:"reason"`
}

// CreateCustomerRecord 是校验并归一化后的落库参数（仓储不再做业务判断）。
type CreateCustomerRecord struct {
	LegalName           string
	SubjectType         string
	USCC                *string // nil = 不填
	RegistrationCountry string
	Region              string
	// SubjectAttribute 写入 customer_profile.subject_attribute（DOMESTIC/OVERSEAS）。
	// 新客户必有值（入口强制）；保留 string 而非指针是因为创建路径不接受「未登记」。
	SubjectAttribute     string
	SettlementCurrency   string
	TaxRate              *string // nil = 未填写；否则已归一化到 4 位小数
	OwnerSalesOperatorID int64
	// ContactName / Remark 写入 customer_profile.contact_name / remark。
	ContactName        string
	Remark             string
	InternalRemark     string
	PaymentType        string
	BillingCycle       int
	VerificationStatus string
	OperatorID         int64
	RequestID          string
	Reason             string
}

// CustomerProfile 是客户基础档案（客户详情页用）。
type CustomerProfile struct {
	RegisteredTaxRate   string `json:"registered_tax_rate"`
	RegistrationCountry string `json:"registration_country"`
	ID                  int64  `json:"id"`
	SubjectID           int64  `json:"subject_id"`
	LegalName           string `json:"legal_name"`
	USCC                string `json:"uscc"`
	SubjectType         string `json:"subject_type"`
	Region              string `json:"region"`
	// SubjectAttribute 是商务主体属性；历史数据为 NULL 时 API 层会回退到 region 再展示。
	SubjectAttribute   string `json:"subject_attribute"`
	SettlementCurrency string `json:"settlement_currency"`
	// SettleCurrency 是 settlement_currency 的同值别名（v2 契约名），不新增库列。
	SettleCurrency       string    `json:"settle_currency"`
	TaxRate              string    `json:"tax_rate"`
	ContactName          string    `json:"contact_name"`
	ContactTitle         string    `json:"contact_title"`
	ContactPhone         string    `json:"contact_phone"`
	ContactEmail         string    `json:"contact_email"`
	GatewayUsername      string    `json:"gateway_username"`
	Remark               string    `json:"remark"`
	InternalRemark       string    `json:"internal_remark"`
	ContractStatus       string    `json:"contract_status"`
	OwnerSalesOperatorID int64     `json:"owner_sales_operator_id"`
	OwnerSalesName       string    `json:"owner_sales_name"`
	OwnerAssignedByAdmin bool      `json:"owner_assigned_by_admin"`
	PaymentType          string    `json:"payment_type"`
	BillingCycle         int       `json:"billing_cycle"`
	CreditLimit          string    `json:"credit_limit"`
	CreditUsed           string    `json:"credit_used"`
	Status               string    `json:"status"`
	Established          bool      `json:"established"`
	CreatedAt            time.Time `json:"created_at"`
	UpdatedAt            time.Time `json:"updated_at"`
}

// 2026-12-11：「看全开、改按责任」。
// 原 AllowsOwner 按 data_scope 判「能不能看」，与客户列表、客户工作台是三处独立实现，
// 改一处漏两处——345b78f 就漏在这里。现在读侧统一不判（客户对所有内部角色可见），
// 写侧统一用 OwnerScope.CanWriteOwner / CanWriteAny（见 write_scope.go）。
// CustomerRegistryStore 是客户创建/档案的持久化端口。
// GetCustomerProfile 返回 (profile, found, inScope, err)：
// found=false → 404；found=true 但 inScope=false → 403（与列表的 owner 过滤口径一致）。
type CustomerRegistryStore interface {
	CreateCustomer(ctx context.Context, in CreateCustomerRecord) (*CustomerProfile, error)
	GetCustomerProfile(ctx context.Context, customerID int64, scope OwnerScope) (*CustomerProfile, bool, bool, error)
	UpdateCustomerProfile(ctx context.Context, in UpdateCustomerProfileRecord) error
	// UpdateCustomerTaxRate 只改税率（需求 10）：返回维护人姓名与维护时间用于留痕展示。
	UpdateCustomerTaxRate(ctx context.Context, in UpdateTaxRateRecord) (*TaxRateMeta, error)
	// ChangeCustomerOwner 超级管理员指定或更换客户长期责任人（0.4.5 PRD 3.8），不转移已有待办。
	ChangeCustomerOwner(ctx context.Context, customerID, newOwnerStaffID, operatorID int64, requestID, reason string) (*ChangeCustomerOwnerResult, error)
}

// ChangeCustomerOwnerInput 超级管理员指定或更换客户责任人入参（0.4.5 PRD 3.8）。
type ChangeCustomerOwnerInput struct {
	OwnerStaffID int64  `json:"owner_staff_id"`
	Reason       string `json:"reason"`
}

// ChangeCustomerOwnerResult 更换客户责任人结果与留痕。
type ChangeCustomerOwnerResult struct {
	OwnerStaffID int64     `json:"owner_staff_id"`
	OwnerName    string    `json:"owner_name"`
	ChangedBy    string    `json:"changed_by"`
	ChangedAt    time.Time `json:"changed_at"`
}

// UpdateCustomerProfileInput contains the fields maintained in the customer profile.
type UpdateCustomerProfileInput struct {
	RegisteredTaxRate   *string
	RegistrationCountry *string
	ContactName         string
	ContactTitle        string
	ContactPhone        string
	ContactEmail        string
	GatewayUsername     string
	Remark              string
	InternalRemark      string
	SubjectAttribute    string
	Reason              string
}

type UpdateCustomerProfileRecord struct {
	RegisteredTaxRate     *string
	RegistrationCountry   *string
	InitialBusinessRegion string
	CustomerID            int64
	ContactName           *string
	ContactTitle          *string
	ContactPhone          *string
	ContactEmail          *string
	GatewayUsername       *string
	Remark                *string
	InternalRemark        *string
	OperatorID            int64
	RequestID             string
	Reason                string
}

// UpdateTaxRateInput 是「维护税率」弹窗的入参（需求 10 §4.3）。
//
// TaxRate 用指针区分两件**必须分开**的事：
//
//	nil  → 清空（落 NULL，显示「未记录」，按地区默认给建议值）
//	"0"  → 明确登记零税率（存 0.0000，显示「0%」）
//
// 用 string 而不是 float：0.06 不能被 JSON float 转成 0.059999999999999998。
type UpdateTaxRateInput struct {
	TaxRate *string `json:"tax_rate"`
	// Note 是本次维护说明，写进 operation_log.reason。必填。
	Note string `json:"note"`
}

// UpdateTaxRateRecord 是校验后的落库参数。
type UpdateTaxRateRecord struct {
	CustomerID int64
	TaxRate    *string // nil = 清空为 NULL
	OperatorID int64
	RequestID  string
	Note       string
}

// TaxRateMeta 是税率维护留痕（谁、什么时候）。
type TaxRateMeta struct {
	By string    `json:"by"`
	At time.Time `json:"at"`
}

// CustomerTaxRateView 是税率维护接口的响应：值 + 留痕。
type CustomerTaxRateView struct {
	TaxRate string       `json:"tax_rate"`
	TaxMeta *TaxRateMeta `json:"tax_meta,omitempty"`
}

// RegistryService 客户创建与基础档案服务。
type RegistryService struct {
	store CustomerRegistryStore
}

// NewRegistryService 构造。
func NewRegistryService(store CustomerRegistryStore) *RegistryService {
	return &RegistryService{store: store}
}

// Create 校验 + 归一化后落库（legal_subject 与 customer_profile 同事务，详见仓储）。
func (s *RegistryService) Create(ctx context.Context, in CreateCustomerInput, operatorID int64, requestID string) (*CustomerProfile, error) {
	if s == nil || s.store == nil {
		return nil, ErrCustomerCreateUnavailable
	}
	record, err := normalizeCreateInput(in, operatorID, requestID)
	if err != nil {
		return nil, err
	}
	return s.store.CreateCustomer(ctx, *record)
}

// UpdateProfile 维护客户主体资料（联系人 / 税率 / 网关用户名 / 备注）。
//
// 存在性与数据域复用 Profile 的判定（404/403 语义与详情一致），
// 校验顺序：格式 → 归一化；任何一项不合法都不落库。
func (s *RegistryService) UpdateProfile(ctx context.Context, customerID int64, in UpdateCustomerProfileInput, scope OwnerScope, operatorID int64, requestID string) (*CustomerProfile, error) {
	if s == nil || s.store == nil {
		return nil, ErrCustomerCreateUnavailable
	}
	profile, found, _, err := s.store.GetCustomerProfile(ctx, customerID, scope)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, ErrCustomerProfileNotFound
	}
	// 改资料是写操作：主体责任人 / 领导 / 运营。看是另一回事（已全开）。
	if !scope.CanWriteOwner(profile.OwnerSalesOperatorID) {
		return nil, ErrCustomerOutOfScope
	}
	record, err := normalizeProfileUpdate(customerID, in, operatorID, requestID)
	if err != nil {
		return nil, err
	}
	if err := s.store.UpdateCustomerProfile(ctx, *record); err != nil {
		return nil, err
	}
	updated, found, _, err := s.store.GetCustomerProfile(ctx, customerID, scope)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, ErrCustomerProfileNotFound
	}
	return updated, nil
}

// UpdateTaxRate 维护客户税率（需求 10 §4.3）。
//
// 与 UpdateProfile 分开的原因：
//   - UpdateProfile 是「主体资料整表单提交」，空字段等于清空（emptyToNil），
//     用它改税率会把联系人/备注一起清掉；
//   - 税率需要「留空(未登记)」与「明确 0%」两种可区分的入参，UpdateProfile 的
//     string 入参表达不了「传了 null」。
//
// 权限与改资料同口径：主体责任人 / 领导 / 运营。
func (s *RegistryService) UpdateTaxRate(ctx context.Context, customerID int64, in UpdateTaxRateInput, scope OwnerScope, operatorID int64, requestID string) (*CustomerTaxRateView, error) {
	if s == nil || s.store == nil {
		return nil, ErrCustomerCreateUnavailable
	}
	profile, found, _, err := s.store.GetCustomerProfile(ctx, customerID, scope)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, ErrCustomerProfileNotFound
	}
	if !scope.CanWriteOwner(profile.OwnerSalesOperatorID) {
		return nil, ErrCustomerOutOfScope
	}
	note := strings.TrimSpace(in.Note)
	if note == "" {
		return nil, ErrCustomerTaxNoteRequired
	}
	if utf8.RuneCountInString(note) > 200 {
		return nil, ErrCustomerReasonTooLong
	}
	var normalized *string
	if in.TaxRate != nil {
		value := strings.TrimSpace(*in.TaxRate)
		if value == "" {
			return nil, ErrCustomerTaxRateInvalid
		}
		parsed, err := decimal.NewFromString(value)
		if err != nil || parsed.IsNegative() || parsed.GreaterThan(decimal.NewFromInt(1)) || parsed.Exponent() < -4 {
			return nil, ErrCustomerTaxRateInvalid
		}
		// 明确填 0 → "0.0000"（与 NULL 严格区分：0% 是运营确认过的事实）。
		fixed := parsed.StringFixed(4)
		normalized = &fixed
	}
	meta, err := s.store.UpdateCustomerTaxRate(ctx, UpdateTaxRateRecord{
		CustomerID: customerID, TaxRate: normalized, OperatorID: operatorID, RequestID: requestID, Note: note,
	})
	if err != nil {
		return nil, err
	}
	view := &CustomerTaxRateView{TaxRate: ""}
	if normalized != nil {
		view.TaxRate = *normalized
	}
	view.TaxMeta = meta
	return view, nil
}

// normalizeProfileUpdate 是主体资料校验的唯一实现处（接口层不重复校验）。
func normalizeProfileUpdate(customerID int64, in UpdateCustomerProfileInput, operatorID int64, requestID string) (*UpdateCustomerProfileRecord, error) {
	if strings.TrimSpace(in.Reason) == "" {
		return nil, ErrCustomerReasonRequired
	}
	contact := strings.TrimSpace(in.ContactName)
	if utf8.RuneCountInString(contact) > 64 {
		return nil, ErrCustomerContactTooLong
	}
	contactTitle := strings.TrimSpace(in.ContactTitle)
	if utf8.RuneCountInString(contactTitle) > 64 {
		return nil, ErrCustomerContactTitleTooLong
	}
	contactPhone := strings.TrimSpace(in.ContactPhone)
	if utf8.RuneCountInString(contactPhone) > 32 {
		return nil, ErrCustomerContactPhoneTooLong
	}
	contactEmail := strings.TrimSpace(in.ContactEmail)
	if utf8.RuneCountInString(contactEmail) > 128 {
		return nil, ErrCustomerContactEmailTooLong
	}
	gateway := strings.TrimSpace(in.GatewayUsername)
	if utf8.RuneCountInString(gateway) > 128 {
		return nil, ErrCustomerGatewayTooLong
	}
	remark := strings.TrimSpace(in.Remark)
	if utf8.RuneCountInString(remark) > 500 {
		return nil, ErrCustomerRemarkTooLong
	}
	internalRemark := strings.TrimSpace(in.InternalRemark)
	if utf8.RuneCountInString(internalRemark) > 128 {
		return nil, ErrCustomerInternalRemarkTooLong
	}
	if strings.TrimSpace(in.SubjectAttribute) != "" {
		return nil, ErrCustomerSubjectAttributeDerived
	}
	var country *string
	var initialBusinessRegion string
	if in.RegistrationCountry != nil {
		code := supply.NormalizeRegistrationCountry(*in.RegistrationCountry)
		if code == "" && strings.TrimSpace(*in.RegistrationCountry) != "" {
			return nil, ErrCustomerRegistrationCountryInvalid
		}
		country = &code
		initialBusinessRegion = supply.RegionForAttribute(supply.SubjectAttributeForCountry(code))
	}
	if in.RegisteredTaxRate != nil && *in.RegisteredTaxRate != "" {
		parsed, err := decimal.NewFromString(*in.RegisteredTaxRate)
		if err != nil || parsed.IsNegative() || parsed.GreaterThan(decimal.NewFromInt(1)) || parsed.Exponent() < -4 {
			return nil, ErrCustomerTaxRateInvalid
		}
	}
	return &UpdateCustomerProfileRecord{
		RegisteredTaxRate:     in.RegisteredTaxRate,
		CustomerID:            customerID,
		ContactName:           emptyToNil(contact),
		ContactTitle:          emptyToNil(contactTitle),
		ContactPhone:          emptyToNil(contactPhone),
		ContactEmail:          emptyToNil(contactEmail),
		GatewayUsername:       emptyToNil(gateway),
		Remark:                emptyToNil(remark),
		InternalRemark:        emptyToNil(internalRemark),
		RegistrationCountry:   country,
		InitialBusinessRegion: initialBusinessRegion,
		OperatorID:            operatorID,
		RequestID:             requestID,
		Reason:                strings.TrimSpace(in.Reason),
	}, nil
}

// emptyToNil 把空串落成 NULL：主体资料里「清空」要真的清掉，不能留空串。
func emptyToNil(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

// Profile 读客户基础档案，带数据域校验。
func (s *RegistryService) Profile(ctx context.Context, customerID int64, scope OwnerScope) (*CustomerProfile, error) {
	if s == nil || s.store == nil {
		return nil, ErrCustomerCreateUnavailable
	}
	if customerID <= 0 {
		return nil, ErrCustomerProfileNotFound
	}
	profile, found, inScope, err := s.store.GetCustomerProfile(ctx, customerID, scope)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, ErrCustomerProfileNotFound
	}
	if !inScope {
		// 理论上不会触发：读侧已全开（见文件头 2026-12-11 说明）。
		return nil, ErrCustomerOutOfScope
	}
	return profile, nil
}

// ChangeOwner 仅超级管理员可指定或更换客户长期责任人（0.4.5 PRD 3.8）。
// 不可清空、写入审计留痕、不转移已分派的在办任务。
func (s *RegistryService) ChangeOwner(ctx context.Context, customerID int64, in ChangeCustomerOwnerInput, isSuperAdmin bool, operatorID int64, requestID string) (*ChangeCustomerOwnerResult, error) {
	if s == nil || s.store == nil {
		return nil, ErrCustomerCreateUnavailable
	}
	if !isSuperAdmin {
		return nil, ErrCustomerOwnerChangeForbidden
	}
	if customerID <= 0 {
		return nil, ErrCustomerProfileNotFound
	}
	if in.OwnerStaffID <= 0 {
		return nil, ErrCustomerOwnerRequired
	}
	reason := strings.TrimSpace(in.Reason)
	if reason == "" {
		return nil, ErrCustomerReasonRequired
	}
	if utf8.RuneCountInString(reason) > 200 {
		return nil, ErrCustomerReasonTooLong
	}
	return s.store.ChangeCustomerOwner(ctx, customerID, in.OwnerStaffID, operatorID, requestID, reason)
}

// normalizeCreateInput 是校验矩阵的唯一实现处（接口层不再重复校验）。
//
// 顺序：先做「不合法就一定拒绝」的格式校验，最后才归一化默认值——
// 这样错误文案能精确指向字段，而不是笼统的「参数错误」。
func normalizeCreateInput(in CreateCustomerInput, operatorID int64, requestID string) (*CreateCustomerRecord, error) {
	name := strings.TrimSpace(in.LegalName)
	if name == "" {
		return nil, ErrCustomerNameRequired
	}
	if utf8.RuneCountInString(name) > customerNameMaxLen {
		return nil, ErrCustomerNameTooLong
	}

	subjectType := strings.ToUpper(strings.TrimSpace(in.SubjectType))
	if subjectType == "" {
		subjectType = defaultSubjectType
	}
	if subjectType != SubjectTypeCompany && subjectType != SubjectTypeIndividual {
		return nil, ErrCustomerSubjectType
	}
	// v1 只放行企业主体（口径已定）：INDIVIDUAL 缺 mobile/real_name 入参，
	// 建出来就是个没有联系方式的孤儿主体，等需求真的出现再把字段补齐一起开放。
	if subjectType != SubjectTypeCompany {
		return nil, ErrCustomerIndividualUnsupported
	}

	// 需求 10：**注册地区是唯一权威**，主体分类与结算币种都由它派生。
	//
	//   region=CN       → subject_attribute=DOMESTIC、settlement_currency=CNY
	//   region=OVERSEAS → subject_attribute=OVERSEAS、settlement_currency=USD
	//
	// 老前端仍在传 subject_attribute / settlement_currency（v2 任务的表单），
	// 这里不再采信：传了与派生值不一致的直接拒绝，提示去改注册地区，
	// 而不是静默覆盖（静默覆盖会让"界面显示一套、库里另一套"）。
	// 0.4.5 需求 3.1/3.3：支持 ISO 3166-1 alpha-2 注册国家/地区（249 国白名单），
	// 若填写了注册国家/地区，则自动派生 region、subject_attribute 与 settlement_currency。
	registrationCountry := supply.NormalizeRegistrationCountry(in.RegistrationCountry)
	if registrationCountry == "" && strings.TrimSpace(in.RegistrationCountry) != "" {
		return nil, ErrCustomerRegistrationCountryInvalid
	}
	region := strings.ToUpper(strings.TrimSpace(in.Region))
	if registrationCountry != "" {
		region = supply.RegionForAttribute(supply.SubjectAttributeForCountry(registrationCountry))
	} else if region == "" {
		// 兼容只传属性的老调用方：region 缺省时按属性反推，分类仍由 region 派生。
		switch strings.ToUpper(strings.TrimSpace(in.SubjectAttribute)) {
		case SubjectAttributeDomestic:
			region = "CN"
		case SubjectAttributeOverseas:
			region = "OVERSEAS"
		}
	}
	// 需求 11：注册地区可空——商城机「只填名称」也能保存（设计 §4.2 ⑤）。
	// region 为空 = 未记录：主体分类与结算币种都派生为空，界面显示「未记录 / 未知」。
	// 唯一不能做的是「拿 CN 兜底」：那会把未知地区显示成国内，等于替用户推断。
	if region != "" && !customerRegions[region] {
		return nil, ErrCustomerRegionInvalid
	}
	// legal_subject.uscc 也存境外企业注册编号。仅国内主体适用统一社会信用代码格式。
	var uscc *string
	if number := strings.TrimSpace(in.USCC); number != "" {
		if region == "CN" {
			number = strings.ToUpper(number)
			if !usccPattern.MatchString(number) {
				return nil, ErrCustomerUSCCInvalid
			}
		} else if utf8.RuneCountInString(number) > 18 {
			return nil, ErrCustomerRegistrationNumberTooLong
		}
		uscc = &number
	}
	wantAttribute, wantCurrency := SubjectAttributeOf(region), SettlementCurrencyOf(region)
	if derived := strings.ToUpper(strings.TrimSpace(in.SubjectAttribute)); derived != "" && derived != wantAttribute {
		return nil, ErrCustomerSubjectAttributeDerived
	}
	if sent := strings.ToUpper(strings.TrimSpace(in.SettlementCurrency)); sent != "" && sent != wantCurrency {
		return nil, ErrCustomerCurrencyMismatch
	}
	subjectAttribute, currency := wantAttribute, wantCurrency

	// 需求 11：不再有「首次业务区域」（first_region）——它和注册地区是两件事，
	// 建档弹窗只剩 6 个字段，没有它。列保留不删（不删有数据的列），只是不再写入。

	var taxRate *string
	if trimmed := strings.TrimSpace(in.TaxRate); trimmed != "" {
		parsed, err := decimal.NewFromString(trimmed)
		if err != nil || parsed.IsNegative() || parsed.GreaterThan(decimal.NewFromInt(1)) || parsed.Exponent() < -4 {
			return nil, ErrCustomerTaxRateInvalid
		}
		// 归一化到 numeric(6,4) 口径，避免 "0.06" 与 "0.0600" 两种写法在库里表现不一致。
		normalized := parsed.StringFixed(4)
		taxRate = &normalized
	}
	// 未填写 → 保持 nil（落 NULL）。
	//
	// 需求 10 改了这里：以前未填会按属性补 6% / 0%，把「系统猜的」写成了「运营登记的」。
	// 现在 NULL = 未登记，展示层按 region 给「按地区默认」建议值（设计 §4.5），
	// 只有运营在弹窗里真的填了（含明确填 0）才算登记。

	// 0.4.5 需求 3.1：新增商机无需指定销售负责人、建档不产生责任人；
	// 允许 OwnerSalesOperatorID == 0（落 NULL），仅拒绝负数。
	if in.OwnerSalesOperatorID < 0 {
		return nil, ErrCustomerOwnerRequired
	}

	paymentType := strings.ToUpper(strings.TrimSpace(in.PaymentType))
	if paymentType == "" {
		paymentType = defaultPaymentType
	}
	if !customerPaymentTypes[paymentType] {
		return nil, ErrCustomerPaymentType
	}

	cycle := defaultBillingCycle
	if in.BillingCycle != nil {
		cycle = *in.BillingCycle
	}
	if cycle < billingCycleMin || cycle > billingCycleMax {
		return nil, ErrCustomerBillingCycle
	}

	internalRemark := strings.TrimSpace(in.InternalRemark)
	if utf8.RuneCountInString(internalRemark) > 128 {
		return nil, ErrCustomerInternalRemarkTooLong
	}

	return &CreateCustomerRecord{
		LegalName:            name,
		SubjectType:          subjectType,
		USCC:                 uscc,
		RegistrationCountry:  registrationCountry,
		Region:               region,
		SubjectAttribute:     subjectAttribute,
		SettlementCurrency:   currency,
		TaxRate:              taxRate,
		OwnerSalesOperatorID: in.OwnerSalesOperatorID,
		ContactName:          strings.TrimSpace(in.ContactName),
		Remark:               strings.TrimSpace(in.Remark),
		InternalRemark:       internalRemark,
		PaymentType:          paymentType,
		BillingCycle:         cycle,
		VerificationStatus:   verificationVerified,
		OperatorID:           operatorID,
		RequestID:            requestID,
		Reason:               strings.TrimSpace(in.Reason),
	}, nil
}
