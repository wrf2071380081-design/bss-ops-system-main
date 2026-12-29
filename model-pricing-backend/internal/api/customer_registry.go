// Package api 的 customer_registry.go：客户创建与基础档案（G4-B1）。
//
// 为什么要有这两个接口：`customer_profile` / `legal_subject` 之前只有读路径，
// 「完整开通」流程没有对象可挂。这里补的是**最小可用**的创建口 + 详情档案口。
//
// 权限（与客户域其它接口同口径，不新造权限码）：
//   - POST /customers      → M8:E（客户管理·编辑）+ 幂等
//   - GET  /customers/:id  → M8:V（客户管理·查看）+ 数据域过滤
//
// 红线：写接口必挂 Idempotency（红线 5）；比例/金额一律字符串传输（红线 1），
// 所以 tax_rate 用字符串接收，避免 JSON float 把 0.06 变成 0.059999999999999998。
package api

import (
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/gin-gonic/gin"

	"model_bss/internal/api/middleware"
	"model_bss/internal/domain/customer"
	"model_bss/pkg/apperr"
	"model_bss/pkg/perm"
	"model_bss/pkg/response"
)

// CustomerRegistryHandler 客户创建与基础档案处理器。
type CustomerRegistryHandler struct {
	svc *customer.RegistryService
}

// NewCustomerRegistryHandler 构造。
func NewCustomerRegistryHandler(svc *customer.RegistryService) *CustomerRegistryHandler {
	return &CustomerRegistryHandler{svc: svc}
}

// customerRegistryErrToAppErr 领域错误 → HTTP 错误码。
//
// 409 只留给「用户能自己解决」的冲突（改名 / 换一张执照），
// 校验类一律 400，数据域越权 403，能力未接线 500。
func customerRegistryErrToAppErr(err error) apperr.Error {
	switch {
	case errors.Is(err, customer.ErrCustomerNameDuplicate),
		errors.Is(err, customer.ErrCustomerUSCCDuplicate),
		errors.Is(err, customer.ErrCustomerOwnerSame):
		return apperr.New(apperr.ErrConflict.Code, err.Error(), apperr.ErrConflict.Status) // 409
	case errors.Is(err, customer.ErrCustomerProfileNotFound):
		return apperr.New(apperr.ErrNotFound.Code, err.Error(), apperr.ErrNotFound.Status) // 404
	case errors.Is(err, customer.ErrCustomerOutOfScope),
		errors.Is(err, customer.ErrCustomerOwnerChangeForbidden):
		return apperr.New(apperr.ErrForbidden.Code, err.Error(), apperr.ErrForbidden.Status) // 403
	case errors.Is(err, customer.ErrCustomerNameRequired),
		errors.Is(err, customer.ErrCustomerNameTooLong),
		errors.Is(err, customer.ErrCustomerSubjectType),
		errors.Is(err, customer.ErrCustomerIndividualUnsupported),
		errors.Is(err, customer.ErrCustomerUSCCInvalid),
		errors.Is(err, customer.ErrCustomerRegistrationNumberTooLong),
		errors.Is(err, customer.ErrCustomerRegionInvalid),
		errors.Is(err, customer.ErrCustomerRegistrationCountryInvalid),
		errors.Is(err, customer.ErrCustomerCurrencyInvalid),
		errors.Is(err, customer.ErrCustomerSubjectAttributeRequired),
		errors.Is(err, customer.ErrCustomerSubjectAttributeInvalid),
		// 需求 10：主体分类由注册地区派生，手填/改属性一律 400，文案指向"改注册地区"。
		errors.Is(err, customer.ErrCustomerSubjectAttributeDerived),
		errors.Is(err, customer.ErrCustomerCurrencyMismatch),
		errors.Is(err, customer.ErrCustomerTaxRateInvalid),
		errors.Is(err, customer.ErrCustomerTaxNoteRequired),
		errors.Is(err, customer.ErrCustomerReasonTooLong),
		errors.Is(err, customer.ErrCustomerReasonRequired),
		errors.Is(err, customer.ErrCustomerContactTooLong),
		errors.Is(err, customer.ErrCustomerContactTitleTooLong),
		errors.Is(err, customer.ErrCustomerContactPhoneTooLong),
		errors.Is(err, customer.ErrCustomerContactEmailTooLong),
		errors.Is(err, customer.ErrCustomerGatewayTooLong),
		errors.Is(err, customer.ErrCustomerRemarkTooLong),
		errors.Is(err, customer.ErrCustomerInternalRemarkTooLong),
		errors.Is(err, customer.ErrCustomerOwnerRequired),
		errors.Is(err, customer.ErrCustomerOwnerNotFound),
		errors.Is(err, customer.ErrCustomerPaymentType),
		errors.Is(err, customer.ErrCustomerBillingCycle):
		return apperr.New(apperr.ErrInvalidParams.Code, err.Error(), apperr.ErrInvalidParams.Status) // 400
	default:
		return apperr.ErrSystem
	}
}

// createCustomerBody 创建客户请求体。
//
// 指针用于区分「没传」与「传了零值」：tax_rate 传空串与不传都算未填写；
// billing_cycle 不传走默认 30，传 0 则视为非法（0 天账期没有业务含义）。
type createCustomerBody struct {
	LegalName           string `json:"legal_name"`
	SubjectType         string `json:"subject_type"`
	USCC                string `json:"uscc"`
	RegistrationCountry string `json:"registration_country"`
	// Region 是历史兼容字段；新商机优先传 registration_country（ISO 两位码）。
	Region string `json:"region"`
	// SubjectAttribute / SettlementCurrency 只为兼容老前端保留接收，业务上不再采信：
	// 传了与 region 派生值不一致的会被拒（提示去改注册地区），一致则忽略。
	SubjectAttribute     string `json:"subject_attribute"`
	SettlementCurrency   string `json:"settlement_currency"`
	TaxRate              string `json:"tax_rate"`
	OwnerSalesOperatorID int64  `json:"owner_sales_operator_id"`
	// ContactName / Remark：原型「新增潜在客户」表单的联系人与备注（规则 38/48 的新增客户入口）。
	ContactName    string `json:"contact_name"`
	Remark         string `json:"remark"`
	InternalRemark string `json:"internal_remark"`
	PaymentType    string `json:"payment_type"`
	// 指针：区分「不传（默认 30）」与「传 0（非法）」。
	BillingCycle *int   `json:"billing_cycle"`
	Reason       string `json:"reason"`
}

// CreateCustomer 新建客户（主体 + 客户档案，单事务）。
//
// @Summary 新建客户（M8:E）
// @Description 一个事务里创建 legal_subject（verification_status 直接 VERIFIED，人工录入已核验）与 customer_profile。同名客户（忽略大小写与首尾空格）返回 409；同一 USCC 已被占用也返回 409。
// @Tags 客户报价
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param Idempotency-Key header string true "幂等键"
// @Param body body createCustomerBody true "legal_name / region / owner_sales_operator_id 必填；主体分类与结算币种由 region 派生"
// @Success 200 {object} api.APIResponse "code=0；data=CustomerProfile"
// @Failure 400 {object} api.APIResponse "code=10001 校验失败（名称/区域/币种/税率/账期/销售）"
// @Failure 401 {object} api.APIResponse "code=10002 未认证"
// @Failure 403 {object} api.APIResponse "code=10003 无 M8:E"
// @Failure 409 {object} api.APIResponse "code=10008 客户名称或统一社会信用代码已存在"
// @Router /api/internal/customers [post]
func (h *CustomerRegistryHandler) CreateCustomer(c *gin.Context) {
	op := middleware.OperatorFrom(c)
	if op == nil {
		response.Error(c, apperr.ErrUnauthorized)
		return
	}
	var body createCustomerBody
	if err := c.ShouldBindJSON(&body); err != nil {
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, fmt.Sprintf("JSON 解析失败：%s", err.Error()), apperr.ErrInvalidParams.Status))
		return
	}
	profile, err := h.svc.Create(c.Request.Context(), customer.CreateCustomerInput{
		LegalName:            body.LegalName,
		SubjectType:          body.SubjectType,
		USCC:                 body.USCC,
		RegistrationCountry:  body.RegistrationCountry,
		Region:               body.Region,
		SubjectAttribute:     body.SubjectAttribute,
		SettlementCurrency:   body.SettlementCurrency,
		TaxRate:              body.TaxRate,
		OwnerSalesOperatorID: body.OwnerSalesOperatorID,
		ContactName:          body.ContactName,
		Remark:               body.Remark,
		InternalRemark:       body.InternalRemark,
		PaymentType:          body.PaymentType,
		BillingCycle:         body.BillingCycle,
		Reason:               body.Reason,
	}, op.StaffID, requestIDOf(c))
	if err != nil {
		// 客户池查重命中（v2 任务 02）：400 + 候选，与供应商侧同一响应形状。
		if writeSubjectDedupError(c, err) {
			return
		}
		response.Error(c, customerRegistryErrToAppErr(err))
		return
	}
	middleware.SetIdempotencyResult(c, profile)
	response.Success(c, customerProfileView(profile))
}

// updateCustomerProfileBody 主体资料维护请求体（原型「档案与办理 → 主体资料」）。
type updateCustomerProfileBody struct {
	RegisteredTaxRate   *string `json:"registered_tax_rate"`
	RegistrationCountry *string `json:"registration_country"`
	ContactName         string  `json:"contact_name"`
	ContactTitle        string  `json:"contact_title"`
	ContactPhone        string  `json:"contact_phone"`
	ContactEmail        string  `json:"contact_email"`
	TaxRate             string  `json:"tax_rate"`
	GatewayUsername     string  `json:"gateway_username"`
	Remark              string  `json:"remark"`
	InternalRemark      string  `json:"internal_remark"`
	// SubjectAttribute 已废弃（需求 10）：主体分类由注册地区派生，传了直接 400。
	// 字段仍接收，是为了让老前端拿到明确的错误文案，而不是静默忽略。
	SubjectAttribute string `json:"subject_attribute"`
	// Region 注册地区（CN/OVERSEAS；空串=清空为未记录）。需求 11 起 region 可空，
	// 这里补上"之后补填"的入口；*string 区分「不改」（nil）与「清空」（""）。
	Region             *string `json:"region"`
	Reason             string  `json:"reason"`
	SettlementCurrency *string `json:"settlement_currency"`
}

// UpdateCustomerProfile 维护客户主体资料（M8:E + 幂等）。
//
// @Summary 维护客户主体资料（M8:E）
// @Description 更新联系人与税率、网关用户名、备注；客户名称与区域不在本接口范围。任何字段校验失败都不落库，成功后写一条 operation_log 便于「操作记录」追溯。
// @Tags 客户报价
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param Idempotency-Key header string true "幂等键"
// @Param id path int64 true "customer_profile.id"
// @Param body body updateCustomerProfileBody true "reason 必填；其余字段可空（空即清空）"
// @Success 200 {object} api.APIResponse "code=0；data=CustomerProfile"
// @Failure 400 {object} api.APIResponse "code=10001 字段校验失败"
// @Failure 401 {object} api.APIResponse "code=10002 未认证"
// @Failure 403 {object} api.APIResponse "code=10003 无 M8:E 或客户超出数据域"
// @Failure 404 {object} api.APIResponse "code=10004 客户不存在"
// @Router /api/internal/customers/{id}/profile [put]
func (h *CustomerRegistryHandler) UpdateCustomerProfile(c *gin.Context) {
	op := middleware.OperatorFrom(c)
	if op == nil {
		response.Error(c, apperr.ErrUnauthorized)
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "customer id 非法", apperr.ErrInvalidParams.Status))
		return
	}
	var body updateCustomerProfileBody
	if err := c.ShouldBindJSON(&body); err != nil {
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, fmt.Sprintf("JSON 解析失败：%s", err.Error()), apperr.ErrInvalidParams.Status))
		return
	}
	if body.Region != nil || body.TaxRate != "" || body.SubjectAttribute != "" || body.SettlementCurrency != nil {
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "主体分类、税率和默认结算币种由注册国家或地区派生", apperr.ErrInvalidParams.Status))
		return
	}
	profile, err := h.svc.UpdateProfile(c.Request.Context(), id, customer.UpdateCustomerProfileInput{
		RegisteredTaxRate:   body.RegisteredTaxRate,
		ContactName:         body.ContactName,
		ContactTitle:        body.ContactTitle,
		ContactPhone:        body.ContactPhone,
		ContactEmail:        body.ContactEmail,
		RegistrationCountry: body.RegistrationCountry,
		GatewayUsername:     body.GatewayUsername,
		Remark:              body.Remark,
		InternalRemark:      body.InternalRemark,
		Reason:              body.Reason,
	}, scopeOf(op), op.StaffID, requestIDOf(c))
	if err != nil {
		response.Error(c, customerRegistryErrToAppErr(err))
		return
	}
	middleware.SetIdempotencyResult(c, profile)
	response.Success(c, customerProfileView(profile))
}

type changeCustomerOwnerBody struct {
	OwnerStaffID int64  `json:"owner_staff_id"`
	Reason       string `json:"reason"`
}

// ChangeCustomerOwner 仅超级管理员可指定或更换客户长期责任人（0.4.5 PRD 3.8）。
func (h *CustomerRegistryHandler) ChangeCustomerOwner(c *gin.Context) {
	op := middleware.OperatorFrom(c)
	if op == nil {
		response.Error(c, apperr.ErrUnauthorized)
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "customer id 非法", apperr.ErrInvalidParams.Status))
		return
	}
	var body changeCustomerOwnerBody
	if err := c.ShouldBindJSON(&body); err != nil {
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, fmt.Sprintf("JSON 解析失败：%s", err.Error()), apperr.ErrInvalidParams.Status))
		return
	}
	isSuperAdmin := slices.Contains(op.Roles, perm.RoleLeader) || slices.Contains(op.Roles, "PLATFORM_ADMIN")
	res, err := h.svc.ChangeOwner(c.Request.Context(), id, customer.ChangeCustomerOwnerInput{
		OwnerStaffID: body.OwnerStaffID,
		Reason:       body.Reason,
	}, isSuperAdmin, op.StaffID, requestIDOf(c))
	if err != nil {
		response.Error(c, customerRegistryErrToAppErr(err))
		return
	}
	middleware.SetIdempotencyResult(c, res)
	response.Success(c, res)
}

// GetCustomerProfile 客户基础档案（M8:V）。
//
// @Summary 客户基础档案（M8:V）
// @Description 返回客户主体与档案基础字段（名称/USCC/主体类型/区域/币种/税率/合同状态/销售归属/账期/授信/状态）。数据域与客户列表一致：SELF / DEPT_SUB 只能看自己归属的客户，越权返回 403。
// @Tags 客户报价
// @Produce json
// @Security BearerAuth
// @Param id path int64 true "customer_profile.id"
// @Success 200 {object} api.APIResponse "code=0；data=CustomerProfile"
// @Failure 400 {object} api.APIResponse "code=10001 客户 ID 非法"
// @Failure 401 {object} api.APIResponse "code=10002 未认证"
// @Failure 403 {object} api.APIResponse "code=10003 无 M8:V 或客户超出数据域"
// @Failure 404 {object} api.APIResponse "code=10004 客户不存在"
// @Router /api/internal/customers/{id} [get]
func (h *CustomerRegistryHandler) GetCustomerProfile(c *gin.Context) {
	op := middleware.OperatorFrom(c)
	if op == nil {
		response.Error(c, apperr.ErrUnauthorized)
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "customer id 非法", apperr.ErrInvalidParams.Status))
		return
	}
	profile, err := h.svc.Profile(c.Request.Context(), id, scopeOf(op))
	if err != nil {
		response.Error(c, customerRegistryErrToAppErr(err))
		return
	}
	response.Success(c, customerProfileView(profile))
}
