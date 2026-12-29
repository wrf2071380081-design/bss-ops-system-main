// Package auth 的 errors.go：内部错误语义与 apperr 码的映射说明。
// 登录链路中 423 / 429 由 apperr.ErrSubjectFrozen / ErrTooManyRequests 表达；
// 账号不存在或密码错误统一按 ErrUnauthorized 返回（不泄露账号是否存在）。
package auth

import (
	"errors"

	"model_bss/pkg/apperr"
)

// 登录链路可判定的内部错误。
var (
	// ErrBadCredentials 账号不存在或密码不匹配。
	ErrBadCredentials = errors.New("bad credentials")
	// ErrLoginLocked 登录失败次数超限，账号暂时锁定。
	ErrLoginLocked = errors.New("login locked")
	// ErrAccountFrozen 主体冻结（资质/信用/停用）。
	ErrAccountFrozen = errors.New("account frozen")
	// ErrAccountInactive 账号非 ACTIVE 状态（非冻结的其他禁用态）。
	ErrAccountInactive = errors.New("account inactive")
	// ErrSupplierExists 手机号/企业已注册。
	ErrSupplierExists = errors.New("supplier exists")
	// ErrInvalidRegister 注册参数不完整/非法。
	ErrInvalidRegister = errors.New("invalid register input")
	// ErrSubjectAttributeRequired 注册时没选商务主体属性（v0.2.3 §3.2 要求显式选择）。
	ErrSubjectAttributeRequired = errors.New("subject attribute required")
	// ErrCreditCodeInvalid 国内主体的统一社会信用代码不是 18 位合法格式。
	ErrCreditCodeInvalid = errors.New("统一社会信用代码须为 18 位数字或大写字母（不含 I O S V Z）")
	// ErrSupplierRegionInvalid 注册时给的区域不在 CN / OVERSEAS 枚举里，
	// 无法派生主体属性与结算币种（v2 任务 08）。
	ErrSupplierRegionInvalid = errors.New("supplier region invalid")
	// 0.4.5 需求 2.1 开户与自主注册校验错误。
	ErrRegistrationCountryRequired = errors.New("请选择有效的注册国家或地区")
	ErrDeploymentNodeRequired      = errors.New("请选择部署节点（国内/海外）")
	ErrCreditCodeRequired          = errors.New("请填写企业注册编号")
	ErrContactRequired             = errors.New("请填写联系人姓名")
	ErrProofRequired               = errors.New("请至少上传一份企业证明")
	ErrPasswordInvalid             = errors.New("密码须为 8～64 位，且同时包含字母和数字")
	ErrOldPasswordWrong            = errors.New("当前密码不正确")
	ErrPhoneUnchanged              = errors.New("新手机号不能与当前绑定手机号相同")
	ErrLastContactMethod           = errors.New("至少保留一种有效的登录联系方式，无法移除")
	ErrAuthConfirmationRequired    = errors.New("请先确认已获得供应商授权")
)

// ToAppErr 把登录链路的内部错误映射为 HTTP 响应错误码。
func ToAppErr(err error) apperr.Error {
	switch {
	case errors.Is(err, ErrAccountFrozen):
		return apperr.ErrSubjectFrozen
	case errors.Is(err, ErrLoginLocked):
		// 产品口径：明确告诉用户"锁多久"，不要用含糊的"稍后再试"（2026-12-09）。
		return apperr.New(apperr.ErrTooManyRequests.Code, "账号已锁定，请 15 分钟后重试", apperr.ErrTooManyRequests.Status)
	case errors.Is(err, ErrBadCredentials), errors.Is(err, ErrAccountInactive):
		return apperr.ErrUnauthorized
	case errors.Is(err, ErrSupplierExists):
		return apperr.New(apperr.ErrConflict.Code, "该手机号已绑定其他供应商账号，请核对或直接登录", apperr.ErrConflict.Status)
	case errors.Is(err, ErrCodeInvalid):
		return apperr.ErrCodeInvalid
	case errors.Is(err, ErrRegistrationCountryRequired),
		errors.Is(err, ErrDeploymentNodeRequired),
		errors.Is(err, ErrCreditCodeRequired),
		errors.Is(err, ErrContactRequired),
		errors.Is(err, ErrProofRequired),
		errors.Is(err, ErrPasswordInvalid),
		errors.Is(err, ErrOldPasswordWrong),
		errors.Is(err, ErrPhoneUnchanged),
		errors.Is(err, ErrLastContactMethod),
		errors.Is(err, ErrAuthConfirmationRequired),
		errors.Is(err, ErrCreditCodeInvalid):
		return apperr.New(apperr.ErrInvalidParams.Code, err.Error(), apperr.ErrInvalidParams.Status)
	case errors.Is(err, ErrInvalidRegister), errors.Is(err, ErrSupplierRegionInvalid),
		errors.Is(err, ErrSubjectAttributeRequired):
		return apperr.ErrInvalidParams
	default:
		return apperr.ErrSystem
	}
}
