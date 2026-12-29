package supply

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/shopspring/decimal"
)

var ErrSupplierRegionLocked = errors.New("supplier region is locked by historical business use")

// 商务主体属性（迁移 000084，产品 v0.2.3 R5/R6/R24）。
//
// 一个主体只有一个属性，它决定结算币种与初始税率：
//
//	DOMESTIC 国内主体 → settlement_currency=CNY，税率缺省 6%
//	OVERSEAS 海外主体 → settlement_currency=USD，税率缺省 0%
//
// 属性 ≠ 业务平台 ≠ 资源部署节点：主体只有一个属性，但可关联国内+海外两个平台。
// 历史数据（000084 之前建档）为 NULL，读取时回退到 region；不用它做业务判定。
const (
	SubjectAttributeDomestic = "DOMESTIC"
	SubjectAttributeOverseas = "OVERSEAS"
)

var (
	// ErrSubjectAttributeRequired：新建主体必须选属性（前端不预选，后端兜底）。
	ErrSubjectAttributeRequired = errors.New("请选择商务主体属性（国内/海外）")
	// ErrSubjectCurrencyMismatch：币种不再独立编辑，只由属性派生；
	// 前端硬传一个不一致的币种属于调用方 bug，直接拒绝而不是静默覆盖。
	ErrSubjectCurrencyMismatch = errors.New("结算币种与主体属性不一致：国内主体只能是 CNY，海外主体只能是 USD")
)

// SubjectAttributeOf 归一化主体属性入参（大写去空格）。空串表示「未登记」。
func SubjectAttributeOf(raw string) string {
	return strings.ToUpper(strings.TrimSpace(raw))
}

// SettleCurrencyForAttribute 是属性 → 结算币种的唯一映射。
// 非枚举值返回空串，由调用方决定报错文案。
func SettleCurrencyForAttribute(attribute string) string {
	switch attribute {
	case SubjectAttributeDomestic:
		return "CNY"
	case SubjectAttributeOverseas:
		return "USD"
	default:
		return ""
	}
}

// RegionForAttribute 是属性 → 历史 region 标记的映射（region 已 DEPRECATED）。
// 之所以继续写 region：uk_supplier_name_region、资源同区域校验等既有逻辑仍在读它，
// 双写保证两者不漂移；但新逻辑不得再用 region 做判定。
func RegionForAttribute(attribute string) string {
	switch attribute {
	case SubjectAttributeDomestic:
		return "CN"
	case SubjectAttributeOverseas:
		return "OVERSEAS"
	default:
		return ""
	}
}

// 税率没有「后端默认值」了（2026-12-17，与交互原型对齐）：
//
//	原型的语义是「输入框里预填 6，用户可见可改可清空」，不是「后端静默补 6%」。
//	后端静默补的后果是：库里出现一批「前端没传、后端自己写的」税率，
//	运营无法区分「确认过 6%」和「没人填于是系统猜了 6%」——这正是需求 10 要消灭的东西。
//
//	所以建档只存用户提交的值：不传 → NULL（未登记），填 0 → 0.0000（明确零税率）。
//	「按地区默认」只保留在展示层（设计 §4.5 三档：明确登记 > 地区默认 > 未记录）。
//	预填由前端在建档表单里做（客户建档向导 / 客户工作台新建弹窗 / 供应商档案表单）。

// 审计状态：读取时由存储层计算，不落库、不参与快照比对。
//
// 历史原因：供应商自助注册（auth.CreateSupplierWithAccount）只写 supplier 与
// account 两张表，不写 operation_log / assignment_log，于是「有档案、无流水」。
// 旧实现让这种缺口直接导致整条档案乃至整个列表返回 500。现在的口径是：
// 档案照样可读，但标记为 INCOMPLETE，由调用方禁用依赖可信依据的写操作。
const (
	SupplierAuditVerified   = ""
	SupplierAuditIncomplete = "INCOMPLETE"
)

// SupplierData contains only ordinary profile fields. Assignment, onboarding,
// website credentials, credit and contract records have separate write paths.
type SupplierData struct {
	RegistrationCountry string  `json:"registration_country"`
	Name                string  `json:"name"`
	Region              string  `json:"region"` // DEPRECATED（000084）：仅历史/展示回退，新逻辑用 SubjectAttribute
	RegistrationNo      string  `json:"registration_no"`
	Contact             string  `json:"contact"`
	Phone               string  `json:"phone"`
	TaxRate             *string `json:"tax_rate"`
	SettlementCurrency  string  `json:"settlement_currency"`
	// SubjectAttribute 是商务主体属性（DOMESTIC / OVERSEAS）。空串 = 历史未登记。
	// 写入时由它派生 SettlementCurrency 与 Region；读取时原样返回数据库值，
	// 「待核对」的回退展示放在 API 层做（不能进 Data，否则会破坏 operation_log 快照比对）。
	SubjectAttribute string `json:"subject_attribute,omitempty"`
	// Remark 是主体档案的自述备注（原型「基础资料」最后一行），与合同/授信的备注无关。
	Remark string `json:"remark"`
	// InternalRemark 是内部备注名（0.4.5 需求 3.2）：仅内部可见与搜索，允许重复与清空，与资料备注 remark 分开保存。
	InternalRemark string `json:"internal_remark,omitempty"`

	// 以下 9 个字段对应 Token-Ops v0.2.1 原型的 b1ContactFields /
	// b1CommercialDefaultFields（迁移 000083），全部是可选自由文本：
	// 空串表示「未填写」，原型里的「预付 / 月结 / T+30」等只是占位提示，不入库。
	ContactTitle       string `json:"contact_title"`
	ContactEmail       string `json:"contact_email"`
	DefaultSettlement  string `json:"default_settlement"`
	DefaultPayment     string `json:"default_payment"`
	InvoicePreference  string `json:"invoice_preference"`
	MinConsumption     string `json:"min_consumption"`
	DataTrainingPolicy string `json:"data_training_policy"`
	LogRetentionPolicy string `json:"log_retention_policy"`
	DefaultSLA         string `json:"default_sla"`
}
type Supplier struct {
	DeploymentNode string       `json:"deployment_node,omitempty"`
	ID             string       `json:"id"`
	BuyerID        string       `json:"buyer_id"`
	Data           SupplierData `json:"data"`
	Aliases        []string     `json:"aliases,omitempty"`
	Status         string       `json:"status"`
	Established    bool         `json:"established"`
	Revision       uint64       `json:"revision,string"`
	CreatedAt      time.Time    `json:"created_at"`
	UpdatedAt      time.Time    `json:"updated_at"`
	// PendingClaim 表示「自助注册后还没人认领」：没有归属流水且审计链不完整。
	// 内部新增一定带归属，所以它只会落在自助注册的主体上（v2 任务 08）。
	PendingClaim bool `json:"pending_claim"`
	// AuditStatus 标记这条档案的审计链是否完整；空值表示完整。
	// 写快照前必须置空，避免把「读取结论」写进历史。
	AuditStatus string `json:"audit_status,omitempty"`
}

// SupplierTaxRateResult 是「维护税率」的结果：只含税率与留痕，不回整份档案。
//
// 为什么不直接回 Supplier：税率维护是单字段动作，回整份档案会让调用方以为
// 其它字段也可能被改过；留痕（谁/何时）才是这类单字段维护真正需要展示的东西。
type SupplierTaxRateResult struct {
	TaxRate *string
	Meta    SupplierTaxRateMeta
}

// SupplierTaxRateMeta 是税率维护留痕（与客户侧同一形状，需求 10 §4.3）。
type SupplierTaxRateMeta struct {
	By string    `json:"by"`
	At time.Time `json:"at"`
}

func (s *Supplier) Clone() *Supplier {
	if s == nil {
		return nil
	}
	copy := *s
	if s.Data.TaxRate != nil {
		rate := *s.Data.TaxRate
		copy.Data.TaxRate = &rate
	}
	copy.Aliases = append([]string(nil), s.Aliases...)
	return &copy
}

// SupplierAliasesAfterRename keeps former names in their original order,
// excluding the current name and case-insensitive duplicates.
func SupplierAliasesAfterRename(existing []string, previousName, currentName string) []string {
	currentKey := strings.ToLower(strings.TrimSpace(currentName))
	seen := make(map[string]struct{}, len(existing)+1)
	aliases := make([]string, 0, len(existing)+1)
	add := func(value string) {
		value = strings.TrimSpace(value)
		key := strings.ToLower(value)
		if key == "" || key == currentKey {
			return
		}
		if _, exists := seen[key]; exists {
			return
		}
		seen[key] = struct{}{}
		aliases = append(aliases, value)
	}
	for _, alias := range existing {
		add(alias)
	}
	add(previousName)
	if len(aliases) == 0 {
		return nil
	}
	return aliases
}
func canonicalSupplierData(data SupplierData) (SupplierData, error) {
	data.Name = strings.TrimSpace(data.Name)
	data.RegistrationNo = strings.TrimSpace(data.RegistrationNo)
	data.Contact = strings.TrimSpace(data.Contact)
	data.Phone = strings.TrimSpace(data.Phone)
	data.Remark = strings.TrimSpace(data.Remark)
	data.InternalRemark = strings.TrimSpace(data.InternalRemark)
	if utf8.RuneCountInString(data.InternalRemark) > 128 {
		return data, invalid("internal_remark", "internal remark must be at most 128 characters")
	}
	// 9 个可选自由文本字段同样只做 trim：不校验枚举、不套格式（邮箱暂不校验）。
	data.ContactTitle = strings.TrimSpace(data.ContactTitle)
	data.ContactEmail = strings.TrimSpace(data.ContactEmail)
	data.DefaultSettlement = strings.TrimSpace(data.DefaultSettlement)
	data.DefaultPayment = strings.TrimSpace(data.DefaultPayment)
	data.InvoicePreference = strings.TrimSpace(data.InvoicePreference)
	data.MinConsumption = strings.TrimSpace(data.MinConsumption)
	data.DataTrainingPolicy = strings.TrimSpace(data.DataTrainingPolicy)
	data.LogRetentionPolicy = strings.TrimSpace(data.LogRetentionPolicy)
	data.DefaultSLA = strings.TrimSpace(data.DefaultSLA)
	if data.Name == "" {
		return data, invalid("name", "supplier name is required")
	}
	// 商务主体属性：可空（历史数据），一旦填写必须是枚举值。
	// 它决定结算币种与 region，所以先归一化属性、再派生这两个字段，最后才校验一致性。
	data.SubjectAttribute = SubjectAttributeOf(data.SubjectAttribute)
	if data.SubjectAttribute != "" && SettleCurrencyForAttribute(data.SubjectAttribute) == "" {
		return data, invalid("subject_attribute", "expected DOMESTIC or OVERSEAS")
	}
	if data.SubjectAttribute != "" {
		wantCurrency := SettleCurrencyForAttribute(data.SubjectAttribute)
		wantRegion := RegionForAttribute(data.SubjectAttribute)
		// 币种不再独立编辑：前端传了就必须与属性一致（不一致是调用方 bug，明确拒绝）。
		if data.SettlementCurrency != "" && data.SettlementCurrency != wantCurrency {
			return data, ErrSubjectCurrencyMismatch
		}
		data.SettlementCurrency = wantCurrency
		// region 已弃用，但仍与属性双写，避免列表筛选/同区域校验读到另一个值。
		data.Region = wantRegion
	}
	if data.Region != "CN" && data.Region != "OVERSEAS" {
		return data, invalid("region", "expected CN or OVERSEAS")
	}
	if !currencyCode.MatchString(data.SettlementCurrency) {
		return data, invalid("settlement_currency", "expected explicit three-letter uppercase currency")
	}
	if data.TaxRate != nil {
		rate, err := monetaryDecimal(*data.TaxRate, "tax_rate", false)
		if err != nil {
			return data, err
		}
		if rate.GreaterThan(decimal.NewFromInt(1)) {
			return data, invalid("tax_rate", "expected ratio between zero and one")
		}
		// 税率统一 4 位小数：supplier.tax_rate 已是 numeric(6,4) 比率口径（迁移 000086）。
		// monetaryDecimal 允许 8 位，这里再收紧，避免 0.06251 被库静默四舍五入，
		// 也避免读侧（4 位）与提交侧（8 位）位数不一致导致「值未变却建版」。
		if !rate.Equal(rate.Round(4)) {
			return data, invalid("tax_rate", "expected at most four decimal places")
		}
		canonicalRate := rate.StringFixed(4)
		data.TaxRate = &canonicalRate
	}
	return data, nil
}
func NewSupplier(id, buyerID string, data SupplierData, now time.Time) (*Supplier, error) {
	if !validID(id) {
		return nil, invalid("id", "expected positive bigint string")
	}
	if !validID(buyerID) {
		return nil, invalid("buyer_id", "expected valid staff bigint string")
	}
	canonical, err := canonicalSupplierData(data)
	if err != nil {
		return nil, err
	}
	return &Supplier{ID: id, BuyerID: buyerID, Data: canonical, Status: "ACTIVE", Revision: 1, CreatedAt: now.UTC(), UpdatedAt: now.UTC()}, nil
}

// Usage includes historical relations, even withdrawn submissions, retired
// resources or archived contracts. All relation writers must share the supplier lock.
type SupplierUsage struct{ HasSubmissions, HasResources, HasContracts bool }

func (u SupplierUsage) LocksRegion() bool {
	return u.HasSubmissions || u.HasResources || u.HasContracts
}

type SupplierOperation struct {
	EntityType string
	EntityID   string
	Action     string
	ActorID    string
	Reason     string
	RequestID  string
	Before     *Supplier
	After      *Supplier
	OccurredAt time.Time
}
type SupplierUnitOfWork interface {
	// Join an existing transaction before opening a new top-level transaction.
	Within(context.Context, func(SupplierTransaction) error) error
}
type SupplierListQuery struct {
	Page, Size int
	Keyword    string
	Region     string
	// PendingClaim 只看「待认领」（无归属流水 + 审计不完整）。走服务端过滤，不在前端筛整页。
	PendingClaim bool
	// SortBy / SortOrder 只给主体档案列表用（需求 11 组合列两个排序键）。
	// 取值由 api 层白名单校验，仓储只接受已校验的列名映射。
	SortBy    string
	SortOrder string
}
type SupplierPage struct {
	List  []Supplier `json:"list"`
	Total int64      `json:"total"`
	Page  int        `json:"page"`
	Size  int        `json:"size"`
}
type SupplierReadStore interface {
	Get(context.Context, string) (*Supplier, error)
	List(context.Context, SupplierListQuery) (*SupplierPage, error)
	// BuyerNames 批量取 internal_staff 姓名（只用来展示归属采购人；
	// 别让前端拿 buyer_id 自己猜名字，也别在这里掺权限判断）。
	BuyerNames(context.Context, []string) (map[string]string, error)
}

// SupplierQualification contains only safe qualification metadata. The native
// supplier_qualification.file_ref value is intentionally never projected.
type SupplierQualification struct {
	ID                string    `json:"id"`
	SupplierID        string    `json:"supplier_id"`
	Name              string    `json:"name"`
	QualificationType string    `json:"qualification_type,omitempty"`
	ValidFrom         *string   `json:"valid_from,omitempty"`
	ValidTo           *string   `json:"valid_to,omitempty"`
	ReviewStatus      *string   `json:"review_status,omitempty"`
	Revision          *uint64   `json:"revision,string,omitempty"`
	CreatedBy         *string   `json:"created_by,omitempty"`
	HasAttachment     bool      `json:"has_attachment"`
	CanDownload       bool      `json:"can_download"`
	FileName          string    `json:"file_name,omitempty"`
	UploadedAt        time.Time `json:"uploaded_at"`
	FileReference     string    `json:"-"`
}

type SupplierQualificationQuery struct {
	Page int
	Size int
}

type SupplierQualificationPage struct {
	List              []SupplierQualification `json:"list"`
	Total             int64                   `json:"total"`
	Page              int                     `json:"page"`
	Size              int                     `json:"size"`
	MetadataSupported bool                    `json:"metadata_supported"`
}

type SupplierQualificationReadStore interface {
	ListQualifications(context.Context, string, SupplierQualificationQuery) (*SupplierQualificationPage, error)
}

type SupplierTransaction interface {
	NextID(context.Context) (string, error)
	SupplierForUpdate(context.Context, string) (*Supplier, error)
	CreateSupplier(context.Context, *Supplier) error
	CreateSupplierAssignment(context.Context, string, string, string, time.Time) error
	// CurrentBuyer 读最新归属（assignment_log 只追加，最新一条 = ORDER BY id DESC）。
	// 没有任何流水时返回空串，不报错。
	CurrentBuyer(context.Context, string) (string, error)
	// AppendBuyerAssignment 只追加一条归属变更流水，绝不 UPDATE 历史行。
	AppendBuyerAssignment(context.Context, string, string, string, string, time.Time) error
	// AdvanceSupplierRevision 只推进 revision/updated_at/updated_by，
	// 并登记 staged 供审计快照比对；不改任何档案字段（归属不在 supplier 表上）。
	AdvanceSupplierRevision(context.Context, *Supplier, uint64, string) error
	UpdateSupplier(context.Context, *Supplier, uint64) error
	SupplierUsage(context.Context, string) (SupplierUsage, error)
	CurrencyEnabled(context.Context, string) (bool, error)
	StaffActive(context.Context, string) (bool, error)
	AppendSupplierOperation(context.Context, SupplierOperation) error
	// LastOperationActor 读某主体最近一条指定动作的审计留痕（维护人姓名快照 + 时间）。
	// 只用于把「谁在什么时候改的」回给前端，不参与任何业务判定。
	LastOperationActor(context.Context, string, string) (string, time.Time, error)
}
