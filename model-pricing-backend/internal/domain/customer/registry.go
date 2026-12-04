package customer

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/shopspring/decimal"

	"model_bss/internal/domain/auth"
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
	ErrCustomerIndividualUnsupported = errors.New("暂不支持个人客户，请按企业主体创建")
	ErrCustomerUSCCInvalid           = errors.New("统一社会信用代码必须是 18 位大写字母或数字")
	ErrCustomerUSCCDuplicate         = errors.New("该统一社会信用代码已被其他主体占用")
	ErrCustomerRegionInvalid         = errors.New("请选择国内或海外主体")
	ErrCustomerCurrencyInvalid       = errors.New("结算币种仅支持 CNY 或 USD")
	// v2 任务 01：商务主体属性（DOMESTIC/OVERSEAS）是权威字段，决定结算币种与初始税率。
	// 币种不再独立编辑：前端硬传一个与属性不一致的币种直接拒绝，不静默覆盖。
	ErrCustomerSubjectAttributeRequired = errors.New("请选择商务主体属性（国内/海外）")
	ErrCustomerSubjectAttributeInvalid  = errors.New("商务主体属性只能是 DOMESTIC 或 OVERSEAS")
	ErrCustomerCurrencyMismatch         = errors.New("结算币种与主体属性不一致：国内主体只能是 CNY，海外主体只能是 USD")
	ErrCustomerTaxRateInvalid           = errors.New("税率必须是 0 到 1 之间、最多 4 位小数的数字")
	ErrCustomerOwnerRequired            = errors.New("请选择归属销售")
	ErrCustomerOwnerNotFound            = errors.New("指定的归属销售不存在")
	ErrCustomerPaymentType              = errors.New("结算方式只能是 PREPAID / MONTHLY / PAYG")
	ErrCustomerBillingCycle             = errors.New("账期天数必须在 1 到 365 之间")
	ErrCustomerNameDuplicate            = errors.New("该客户名称已存在")
	// 主体资料维护（原型「档案与办理 → 主体资料」）的字段级错误。
	ErrCustomerReasonRequired  = errors.New("请填写操作说明")
	ErrCustomerContactTooLong  = errors.New("联系人不能超过 64 个字符")
	ErrCustomerGatewayTooLong  = errors.New("网关用户名不能超过 128 个字符")
	ErrCustomerRemarkTooLong   = errors.New("备注不能超过 500 个字符")
	ErrCustomerProfileNotFound = errors.New("客户不存在")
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

// CreateCustomerInput 是创建客户的入参。
//
// TaxRate 用字符串而不是 float：与本仓库「金额/比例一律字符串传输」的口径一致，
// 也避免 0.06 被 JSON float 转成 0.059999999999999998。
type CreateCustomerInput struct {
	LegalName   string `json:"legal_name"`
	SubjectType string `json:"subject_type"`
	USCC        string `json:"uscc"`
	Region      string `json:"region"`
	// SubjectAttribute 新建必填（DOMESTIC/OVERSEAS）。它决定 SettlementCurrency 与 Region，
	// 后两者由后端派生，前端传了不一致的值按参数错误拒绝。
	SubjectAttribute     string `json:"subject_attribute"`
	FirstRegion          string `json:"first_region"`
	SettlementCurrency   string `json:"settlement_currency"`
	TaxRate              string `json:"tax_rate"`
	OwnerSalesOperatorID int64  `json:"owner_sales_operator_id"`
	// ContactName / Remark 对应原型「新增潜在客户」表单的联系人与备注。
	// 2026-12-01：客户管理页补「新增客户」入口（规则 38/48 要求），这两个字段随之可用。
	ContactName string `json:"contact_name"`
	Remark      string `json:"remark"`
	PaymentType string `json:"payment_type"`
	// BillingCycle 用指针：不传 → 默认 30；传 0 必须报错（0 天账期没有业务含义），
	// 普通 int 无法区分「没传」与「传了 0」。
	BillingCycle *int   `json:"billing_cycle"`
	Reason       string `json:"reason"`
}

// CreateCustomerRecord 是校验并归一化后的落库参数（仓储不再做业务判断）。
type CreateCustomerRecord struct {
	LegalName   string
	SubjectType string
	USCC        *string // nil = 不填
	Region      string
	// SubjectAttribute 写入 customer_profile.subject_attribute（DOMESTIC/OVERSEAS）。
	// 新客户必有值（入口强制）；保留 string 而非指针是因为创建路径不接受「未登记」。
	SubjectAttribute     string
	// FirstRegion 写入 customer_profile.first_region（CN/OVERSEAS）。仅创建时写，之后不更新。
	FirstRegion          string
	SettlementCurrency   string
	TaxRate              *string // nil = 未填写；否则已归一化到 4 位小数
	OwnerSalesOperatorID int64
	// ContactName / Remark 写入 customer_profile.contact_name / remark。
	ContactName string
	Remark      string
	PaymentType          string
	BillingCycle         int
	VerificationStatus   string
	OperatorID           int64
	RequestID            string
	Reason               string
}

// CustomerProfile 是客户基础档案（客户详情页用）。
type CustomerProfile struct {
	ID          int64  `json:"id"`
	SubjectID   int64  `json:"subject_id"`
	LegalName   string `json:"legal_name"`
	USCC        string `json:"uscc"`
	SubjectType string `json:"subject_type"`
	Region      string `json:"region"`
	// SubjectAttribute 是商务主体属性；历史数据为 NULL 时 API 层会回退到 region 再展示。
	SubjectAttribute   string `json:"subject_attribute"`
	SettlementCurrency string `json:"settlement_currency"`
	// SettleCurrency 是 settlement_currency 的同值别名（v2 契约名），不新增库列。
	SettleCurrency       string    `json:"settle_currency"`
	TaxRate              string    `json:"tax_rate"`
	ContactName          string    `json:"contact_name"`
	GatewayUsername      string    `json:"gateway_username"`
	Remark               string    `json:"remark"`
	ContractStatus       string    `json:"contract_status"`
	OwnerSalesOperatorID int64     `json:"owner_sales_operator_id"`
	OwnerSalesName       string    `json:"owner_sales_name"`
	PaymentType          string    `json:"payment_type"`
	BillingCycle         int       `json:"billing_cycle"`
	CreditLimit          string    `json:"credit_limit"`
	CreditUsed           string    `json:"credit_used"`
	Status               string    `json:"status"`
	CreatedAt            time.Time `json:"created_at"`
	UpdatedAt            time.Time `json:"updated_at"`
}

// AllowsOwner 判断该数据域能否看到「归属为 ownerSalesOperatorID」的客户。
//
// 与客户列表 api.CustomerWorkspaceRuntime.ListCustomers 的过滤口径一一对应：
// SELF / DEPT_SUB 只能看自己归属的客户，ALL（或未注入，例如系统内部调用）全量可见。
// 放在领域层而不是各仓储里，是为了避免「列表一套判定、详情另一套」的漂移。
func (s OwnerScope) AllowsOwner(ownerSalesOperatorID int64) bool {
	switch s.DataScope {
	case auth.ScopeSELF, auth.ScopeDEPTSUB:
		return s.StaffID > 0 && s.StaffID == ownerSalesOperatorID
	default:
		return true
	}
}

// CustomerRegistryStore 是客户创建/档案的持久化端口。
// GetCustomerProfile 返回 (profile, found, inScope, err)：
// found=false → 404；found=true 但 inScope=false → 403（与列表的 owner 过滤口径一致）。
type CustomerRegistryStore interface {
	CreateCustomer(ctx context.Context, in CreateCustomerRecord) (*CustomerProfile, error)
	GetCustomerProfile(ctx context.Context, customerID int64, scope OwnerScope) (*CustomerProfile, bool, bool, error)
	UpdateCustomerProfile(ctx context.Context, in UpdateCustomerProfileRecord) error
}

// UpdateCustomerProfileInput 是「主体资料」的可编辑字段（原型档案与办理 → 主体资料）。
// 客户名称与区域在 legal_subject 上，本轮不改名/改区域，只维护联系人、税率、网关用户名与备注。
type UpdateCustomerProfileInput struct {
	ContactName     string `json:"contact_name"`
	TaxRate         string `json:"tax_rate"`
	GatewayUsername string `json:"gateway_username"`
	Remark          string `json:"remark"`
	// SubjectAttribute 只有内部员工能改（本接口本身就挂在内部门户 + M8:E）。
	// 空串 = 本次不改；一旦改动，结算币种与 region 由后端同步派生。
	SubjectAttribute string `json:"subject_attribute"`
	Reason           string `json:"reason"`
}

// UpdateCustomerProfileRecord 是校验后的落库参数。
type UpdateCustomerProfileRecord struct {
	CustomerID      int64
	ContactName     *string // nil = 清空
	TaxRate         *string // nil = 未填写；否则归一化到 4 位小数
	GatewayUsername *string
	Remark          *string
	// SubjectAttribute nil = 本次不改属性；非 nil 时库同时重算 settlement_currency / region。
	SubjectAttribute *string
	OperatorID       int64
	RequestID        string
	Reason           string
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
	if _, found, inScope, err := s.store.GetCustomerProfile(ctx, customerID, scope); err != nil {
		return nil, err
	} else if !found {
		return nil, ErrCustomerProfileNotFound
	} else if !inScope {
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

// normalizeProfileUpdate 是主体资料校验的唯一实现处（接口层不重复校验）。
func normalizeProfileUpdate(customerID int64, in UpdateCustomerProfileInput, operatorID int64, requestID string) (*UpdateCustomerProfileRecord, error) {
	if strings.TrimSpace(in.Reason) == "" {
		return nil, ErrCustomerReasonRequired
	}
	contact := strings.TrimSpace(in.ContactName)
	if utf8.RuneCountInString(contact) > 64 {
		return nil, ErrCustomerContactTooLong
	}
	gateway := strings.TrimSpace(in.GatewayUsername)
	if utf8.RuneCountInString(gateway) > 128 {
		return nil, ErrCustomerGatewayTooLong
	}
	remark := strings.TrimSpace(in.Remark)
	if utf8.RuneCountInString(remark) > 500 {
		return nil, ErrCustomerRemarkTooLong
	}
	taxRate, err := normalizeTaxRate(in.TaxRate)
	if err != nil {
		return nil, err
	}
	// 主体属性：空串 = 本次不改（老前端/未上送不误清空历史值）；一旦上送必须合法。
	var subjectAttribute *string
	if trimmed := strings.ToUpper(strings.TrimSpace(in.SubjectAttribute)); trimmed != "" {
		if trimmed != SubjectAttributeDomestic && trimmed != SubjectAttributeOverseas {
			return nil, ErrCustomerSubjectAttributeInvalid
		}
		subjectAttribute = &trimmed
	}
	return &UpdateCustomerProfileRecord{
		CustomerID:       customerID,
		ContactName:      emptyToNil(contact),
		GatewayUsername:  emptyToNil(gateway),
		Remark:           emptyToNil(remark),
		TaxRate:          taxRate,
		SubjectAttribute: subjectAttribute,
		OperatorID:       operatorID,
		RequestID:        requestID,
		Reason:           strings.TrimSpace(in.Reason),
	}, nil
}

// emptyToNil 把空串落成 NULL：主体资料里「清空」要真的清掉，不能留空串。
func emptyToNil(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

// normalizeTaxRate 接受 0.06 或 6 两种写法，统一按「比率、4 位小数」入库。
func normalizeTaxRate(raw string) (*string, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return nil, nil
	}
	parsed, err := strconv.ParseFloat(value, 64)
	if err != nil || parsed < 0 || parsed > 100 {
		return nil, ErrCustomerTaxRateInvalid
	}
	if parsed > 1 {
		parsed = parsed / 100
	}
	normalized := strconv.FormatFloat(parsed, 'f', 4, 64)
	return &normalized, nil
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
		// 与客户列表同一口径：SELF/DEPT_SUB 只能看自己归属的客户。
		return nil, ErrCustomerOutOfScope
	}
	return profile, nil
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

	var uscc *string
	if trimmed := strings.ToUpper(strings.TrimSpace(in.USCC)); trimmed != "" {
		if !usccPattern.MatchString(trimmed) {
			return nil, ErrCustomerUSCCInvalid
		}
		uscc = &trimmed
	}

	// 商务主体属性：新建必填（前端不预选），它决定区域与结算币种。
	subjectAttribute := strings.ToUpper(strings.TrimSpace(in.SubjectAttribute))
	if subjectAttribute == "" {
		return nil, ErrCustomerSubjectAttributeRequired
	}
	if subjectAttribute != SubjectAttributeDomestic && subjectAttribute != SubjectAttributeOverseas {
		return nil, ErrCustomerSubjectAttributeInvalid
	}
	wantRegion, wantCurrency := "CN", supportedCurrencyCNY
	if subjectAttribute == SubjectAttributeOverseas {
		wantRegion, wantCurrency = "OVERSEAS", supportedCurrencyUSD
	}

	// 首次业务区域：一次性事实，与主体属性同值域（CN/OVERSEAS）。
	// 未传时回落到主体派生区域，保证历史调用方（老前端）不被打断；
	// 传了非法值则拒绝，避免脏值进库。
	firstRegion := strings.ToUpper(strings.TrimSpace(in.FirstRegion))
	if firstRegion == "" {
		firstRegion = wantRegion
	} else if firstRegion != "CN" && firstRegion != "OVERSEAS" {
		return nil, ErrCustomerSubjectAttributeInvalid
	}
	region := strings.ToUpper(strings.TrimSpace(in.Region))
	if region == "" {
		region = wantRegion
	}
	if !customerRegions[region] {
		return nil, ErrCustomerRegionInvalid
	}
	if region != wantRegion {
		// 区域与属性必须自洽（业务平台由区域表达，主体属性由属性表达）。
		return nil, ErrCustomerRegionInvalid
	}

	currency := strings.ToUpper(strings.TrimSpace(in.SettlementCurrency))
	if currency == "" {
		currency = wantCurrency
	}
	if !currencyPattern.MatchString(currency) || (currency != supportedCurrencyCNY && currency != supportedCurrencyUSD) {
		return nil, ErrCustomerCurrencyInvalid
	}
	if currency != wantCurrency {
		// 币种只由属性派生；前端硬传不一致的值是调用方 bug，明确拒绝。
		return nil, ErrCustomerCurrencyMismatch
	}

	var taxRate *string
	if trimmed := strings.TrimSpace(in.TaxRate); trimmed != "" {
		parsed, err := decimal.NewFromString(trimmed)
		if err != nil || parsed.IsNegative() || parsed.GreaterThan(decimal.NewFromInt(1)) || parsed.Exponent() < -4 {
			return nil, ErrCustomerTaxRateInvalid
		}
		// 归一化到 numeric(6,4) 口径，避免 "0.06" 与 "0.0600" 两种写法在库里表现不一致。
		normalized := parsed.StringFixed(4)
		taxRate = &normalized
	} else {
		// 新建时未显式填写 → 按属性给缺省税率：国内 6%、海外 0%。
		// 「显式传 0」走上面的分支落 0.0000，与「未填写」(NULL) 严格区分。
		defaultRate := "0.0600"
		if subjectAttribute == SubjectAttributeOverseas {
			defaultRate = "0.0000"
		}
		taxRate = &defaultRate
	}

	if in.OwnerSalesOperatorID <= 0 {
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

	return &CreateCustomerRecord{
		LegalName:            name,
		SubjectType:          subjectType,
		USCC:                 uscc,
		Region:               region,
		SubjectAttribute:     subjectAttribute,
		FirstRegion:          firstRegion,
		SettlementCurrency:   currency,
		TaxRate:              taxRate,
		OwnerSalesOperatorID: in.OwnerSalesOperatorID,
		ContactName:          strings.TrimSpace(in.ContactName),
		Remark:              strings.TrimSpace(in.Remark),
		PaymentType:          paymentType,
		BillingCycle:         cycle,
		VerificationStatus:   verificationVerified,
		OperatorID:           operatorID,
		RequestID:            requestID,
		Reason:               strings.TrimSpace(in.Reason),
	}, nil
}
