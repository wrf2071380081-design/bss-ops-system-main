// Package api 中本文件实现认证接口：登录 / 登出（三门户共用，portal 由路由前缀决定）。
package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"model_bss/internal/domain/auth"
	"model_bss/pkg/apperr"
	"model_bss/pkg/response"
)

// LoginHandler 返回 POST /api/{portal}/auth/login 的处理函数。
// portal 来自路由前缀（internal/supplier/customer），不从请求体读取。
//
// TODO(后续阶段)：手机号 OTP 与微信授权登录（H5/小程序）未实现。
// 接入点：
//   - OTP：新增 POST /api/{portal}/auth/otp/send 与 /auth/otp/login，
//     校验走 pkg/cache（验证码 TTL 5min），复用本文件的 role_snapshot 装配与建会话逻辑；
//   - 微信：POST /api/{portal}/auth/wx/login 收 code，换 openid 后按 account.wx_openid 定位账号。
//
// @Summary 登录（三门户共用，portal 由路由前缀决定）
// @Description 账号密码登录。成功返回 token（明文仅在响应中出现一次，服务端只存 sha256）与权限包快照 role_snapshot。连续失败 5 次锁定 15 分钟（429）；主体冻结返回 423。
// @Tags 认证
// @Accept json
// @Produce json
// @Param body body auth.LoginRequest true "登录参数"
// @Success 200 {object} api.APIResponse "code=0；data={token, snapshot}"
// @Failure 400 {object} api.APIResponse "code=10001 参数校验失败"
// @Failure 401 {object} api.APIResponse "code=10002 账号或密码错误"
// @Failure 423 {object} api.APIResponse "code=10006 主体已冻结"
// @Failure 429 {object} api.APIResponse "code=10007 失败次数超限，锁定 15 分钟"
// @Router /api/internal/auth/login [post]
// @Router /api/supplier/auth/login [post]
// @Router /api/customer/auth/login [post]
func LoginHandler(svc *auth.Service, portal string) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req auth.LoginRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			response.Error(c, apperr.ErrInvalidParams)
			return
		}
		if req.LoginID == "" || req.Password == "" {
			response.Error(c, apperr.ErrInvalidParams)
			return
		}
		// 失败锁定在 auth.Service 里（同一 login_id 连续 5 次失败 → 锁定 15 分钟，
		// 锁定期间正确密码也拒绝）。这里只负责把错误翻成响应。
		res, err := svc.Login(c.Request.Context(), strings.ToUpper(portal), req.LoginID, req.Password, c.ClientIP())
		if err != nil {
			response.Error(c, auth.ToAppErr(err))
			return
		}
		response.Success(c, res)
	}
}

// LogoutHandler 返回 POST /api/{portal}/auth/logout 的处理函数。
//
// @Summary 登出（吊销当前会话）
// @Description 按 Authorization 头中的 Bearer token 吊销会话（revoked=true）。成功返回 204 无响应体。
// @Tags 认证
// @Accept json
// @Produce json
// @Security BearerAuth
// @Success 204 "会话已吊销"
// @Failure 401 {object} api.APIResponse "code=10002 未携带或非法 token"
// @Router /api/internal/auth/logout [post]
// @Router /api/supplier/auth/logout [post]
// @Router /api/customer/auth/logout [post]
func LogoutHandler(svc *auth.Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		token := bearerFromHeader(c)
		if token == "" {
			response.Error(c, apperr.ErrUnauthorized)
			return
		}
		if err := svc.Logout(c.Request.Context(), token); err != nil {
			response.Error(c, auth.ToAppErr(err))
			return
		}
		c.Status(http.StatusNoContent)
	}
}

// bearerFromHeader 提取 Authorization: Bearer <token>。
// TODO：与 internal/api/middleware 的解析逻辑重复，待中间件包稳定后合并为一处。
func bearerFromHeader(c *gin.Context) string {
	h := c.GetHeader("Authorization")
	const prefix = "Bearer "
	if len(h) <= len(prefix) || h[:len(prefix)] != prefix {
		return ""
	}
	return h[len(prefix):]
}

// SupplierMobileLoginRequest 供应商手机号+验证码登录。
type SupplierMobileLoginRequest struct {
	Mobile string `json:"mobile"`
	Code   string `json:"code"`
}

// SendOTPRequest 发码请求。
type SendOTPRequest struct {
	Mobile string `json:"mobile"`
	// Scene 仅允许 login / register。
	Scene string `json:"scene"`
	// CaptchaID / CaptchaCode 是图形验证码（2026-12-09）：发短信前必须先过这一关，
	// 用来挡住"脚本直接刷短信"。图形码只保护发码动作，不保护登录本身。
	CaptchaID   string `json:"captcha_id"`
	CaptchaCode string `json:"captcha_code"`
}

// CaptchaHandler 返回 GET /api/{internal|supplier}/auth/captcha 的处理函数。
//
// 返回 {captcha_id, image}：image 是 data:image/png;base64,...，前端直接塞 <img src>。
// 存储是一次性的（校验即删）、TTL 2 分钟，见 domain/auth/captcha.go。
func CaptchaHandler(svc *auth.CaptchaService) gin.HandlerFunc {
	return func(c *gin.Context) {
		if svc == nil {
			response.Error(c, apperr.ErrCaptchaInvalid)
			return
		}
		answer, err := svc.Issue()
		if err != nil {
			response.Error(c, apperr.ErrCaptchaInvalid)
			return
		}
		// 不缓存：每次请求都要新图。
		c.Header("Cache-Control", "no-store")
		response.Success(c, gin.H{"captcha_id": answer.ID, "image": answer.Image})
	}
}

// SendOTPHandler 返回 POST /api/supplier/auth/otp/send 的处理函数。
//
// 匿名接口：靠同号冷却 + 同号/同 IP 小时配额防刷，不引入图形码（原型无此步骤）。
func SendOTPHandler(otp *auth.OTPService, captcha *auth.CaptchaService) gin.HandlerFunc {
	return func(c *gin.Context) {
		if otp == nil {
			response.Error(c, apperr.ErrSMSUnavailable)
			return
		}
		var req SendOTPRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			response.Error(c, apperr.ErrInvalidParams)
			return
		}
		// 与登录/注册同一套归一化（去首尾空白 + 去中间空格），否则会出现"发码存 A、验码查 B"。
		req.Mobile = auth.NormalizeMobile(req.Mobile)
		req.Scene = strings.TrimSpace(req.Scene)
		if req.Mobile == "" || req.Scene == "" {
			response.Error(c, apperr.ErrInvalidParams)
			return
		}
		// 先过图形码，再发短信：图形码不通过绝不触发短信通道（不花短信费、不构成骚扰）。
		// 注意顺序：图形码消费发生在 OTP 冷却/配额校验之前——被挡的人不会占用配额。
		if captcha == nil || !captcha.Verify(req.CaptchaID, req.CaptchaCode) {
			response.Error(c, apperr.ErrCaptchaInvalid)
			return
		}
		retryAfter, err := otp.Send(c.Request.Context(), req.Mobile, req.Scene, c.ClientIP())
		if err != nil {
			response.Error(c, otpToAppErr(err))
			return
		}
		response.Success(c, gin.H{
			"expires_in":  int(otp.TTL().Seconds()),
			"retry_after": int(retryAfter.Seconds()),
		})
	}
}

// otpToAppErr 把 OTP 的内部错误收敛成对外的三个业务码。
//
// 不区分「码错 / 过期 / 已用」：一旦区分，外部就能据此判断某个号码是否在流程里。
func otpToAppErr(err error) apperr.Error {
	switch {
	case errors.Is(err, auth.ErrSMSTooFrequent):
		return apperr.ErrSMSThrottled
	case errors.Is(err, auth.ErrSMSUnavailable):
		return apperr.ErrSMSUnavailable
	case errors.Is(err, auth.ErrCodeInvalid), errors.Is(err, auth.ErrBadCredentials):
		return apperr.ErrCodeInvalid
	default:
		return apperr.ErrInvalidParams
	}
}

// SupplierMobileLoginHandler 返回 POST /api/supplier/auth/login-mobile 的处理函数。
// 验证码由 OTP 服务校验（未注入 OTP 时才退回固定码）。
func SupplierMobileLoginHandler(svc *auth.Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req SupplierMobileLoginRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			response.Error(c, apperr.ErrInvalidParams)
			return
		}
		req.Mobile = auth.NormalizeMobile(req.Mobile)
		if req.Mobile == "" || req.Code == "" {
			response.Error(c, apperr.ErrInvalidParams)
			return
		}
		res, err := svc.LoginSupplierByMobile(c.Request.Context(), req.Mobile, req.Code)
		if err != nil {
			response.Error(c, auth.ToAppErr(err))
			return
		}
		response.Success(c, res)
	}
}

// SupplierRegisterRequest 供应商注册（原型：手机号+验证码+企业信息）。
type SupplierRegisterRequest struct {
	Mobile      string `json:"mobile"`
	Code        string `json:"code"`
	CompanyName string `json:"company_name"`
	// SubjectAttribute：商务主体属性 DOMESTIC / OVERSEAS，必填且不预选
	// （v0.2.3 版本变更说明 §3.2：不由平台、部署位置、税率或币种反推）。
	SubjectAttribute string `json:"subject_attribute"`
	Region           string `json:"region"` // 历史 region 标记，仅用于一致性校验
	CreditCode       string `json:"credit_code"`
	Contact          string `json:"contact"`
	LicenseName      string `json:"license_name"`
	Agreement        bool   `json:"agreement"`
}

// SupplierRegisterHandler 返回 POST /api/supplier/auth/register 的处理函数。
func SupplierRegisterHandler(svc *auth.Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req SupplierRegisterRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			response.Error(c, apperr.ErrInvalidParams)
			return
		}
		if !req.Agreement {
			response.Error(c, apperr.ErrInvalidParams)
			return
		}
		res, err := svc.RegisterSupplier(c.Request.Context(), auth.SupplierRegisterInput{
			Phone:            req.Mobile,
			Code:             req.Code,
			CompanyName:      req.CompanyName,
			SubjectAttribute: req.SubjectAttribute,
			Region:           req.Region,
			CreditCode:       req.CreditCode,
			Contact:          req.Contact,
			LicenseName:      req.LicenseName,
		})
		if err != nil {
			// 主体查重命中（v2 任务 02）：自助注册与内部新增同一套校验，返回 400 + 候选。
			if writeSubjectDedupError(c, err) {
				return
			}
			response.Error(c, auth.ToAppErr(err))
			return
		}
		response.Success(c, res)
	}
}
