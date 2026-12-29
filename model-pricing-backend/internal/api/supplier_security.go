package api

import (
	"strings"

	"github.com/gin-gonic/gin"

	"model_bss/internal/api/middleware"
	"model_bss/internal/domain/auth"
	"model_bss/pkg/apperr"
	"model_bss/pkg/response"
)

// SupplierSecurityHandler 提供供应商门户「账号安全」相关接口（0.4.5 需求 2.2）。
// 身份严格从登录态 op.AccountID 解析，绝不接受请求参数指定账号。
type SupplierSecurityHandler struct {
	authSvc *auth.Service
	otp     *auth.OTPService
}

func NewSupplierSecurityHandler(authSvc *auth.Service, otp *auth.OTPService) *SupplierSecurityHandler {
	return &SupplierSecurityHandler{authSvc: authSvc, otp: otp}
}

func (h *SupplierSecurityHandler) getSecurity(c *gin.Context) {
	op := middleware.OperatorFrom(c)
	if op == nil || op.OperatorType != "SUPPLIER" || op.AccountID <= 0 {
		response.Error(c, apperr.ErrUnauthorized)
		return
	}
	view, err := h.authSvc.GetAccountSecurity(c.Request.Context(), op.AccountID)
	if err != nil {
		response.Error(c, auth.ToAppErr(err))
		return
	}
	response.Success(c, view)
}

type supplierChangePasswordRequest struct {
	OldPassword string `json:"old_password"`
	NewPassword string `json:"new_password"`
}

func (h *SupplierSecurityHandler) changePassword(c *gin.Context) {
	op := middleware.OperatorFrom(c)
	if op == nil || op.OperatorType != "SUPPLIER" || op.AccountID <= 0 {
		response.Error(c, apperr.ErrUnauthorized)
		return
	}
	var req supplierChangePasswordRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Error(c, apperr.ErrInvalidParams)
		return
	}
	if err := h.authSvc.ChangePassword(c.Request.Context(), op.AccountID, req.OldPassword, req.NewPassword); err != nil {
		response.Error(c, auth.ToAppErr(err))
		return
	}
	response.Success(c, gin.H{"must_change_password": false})
}

type supplierSecurityOTPRequest struct {
	Scene string `json:"scene"`
	Phone string `json:"phone"` // 仅 scene=bind_phone 时用于指定待验证的新手机号
}

func (h *SupplierSecurityHandler) sendSecurityOTP(c *gin.Context) {
	op := middleware.OperatorFrom(c)
	if op == nil || op.OperatorType != "SUPPLIER" || op.AccountID <= 0 {
		response.Error(c, apperr.ErrUnauthorized)
		return
	}
	if h.otp == nil {
		response.Error(c, apperr.ErrSMSUnavailable)
		return
	}
	var req supplierSecurityOTPRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Error(c, apperr.ErrInvalidParams)
		return
	}
	scene := strings.TrimSpace(req.Scene)
	sec, err := h.authSvc.GetAccountSecurity(c.Request.Context(), op.AccountID)
	if err != nil {
		response.Error(c, auth.ToAppErr(err))
		return
	}
	var targetPhone string
	switch scene {
	case auth.OTPSceneResetPassword, auth.OTPSceneVerifyIdentity:
		targetPhone = auth.NormalizeMobile(sec.Phone)
		if targetPhone == "" {
			response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "当前账号尚未绑定有效手机号", 400))
			return
		}
	case auth.OTPSceneBindPhone:
		targetPhone = auth.NormalizeMobile(req.Phone)
		if targetPhone == "" {
			response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "请输入正确的新手机号", 400))
			return
		}
		if targetPhone == auth.NormalizeMobile(sec.Phone) {
			response.Error(c, auth.ToAppErr(auth.ErrPhoneUnchanged))
			return
		}
	default:
		response.Error(c, apperr.ErrInvalidParams)
		return
	}
	retryAfter, err := h.otp.Send(c.Request.Context(), targetPhone, scene, c.ClientIP())
	if err != nil {
		response.Error(c, otpToAppErr(err))
		return
	}
	response.Success(c, gin.H{
		"expires_in":  int(h.otp.TTL().Seconds()),
		"retry_after": int(retryAfter.Seconds()),
	})
}

type supplierResetPasswordByOTPRequest struct {
	Code        string `json:"code"`
	NewPassword string `json:"new_password"`
}

func (h *SupplierSecurityHandler) resetPasswordByOTP(c *gin.Context) {
	op := middleware.OperatorFrom(c)
	if op == nil || op.OperatorType != "SUPPLIER" || op.AccountID <= 0 {
		response.Error(c, apperr.ErrUnauthorized)
		return
	}
	var req supplierResetPasswordByOTPRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Error(c, apperr.ErrInvalidParams)
		return
	}
	if err := h.authSvc.ResetPasswordByPhoneOTP(c.Request.Context(), op.AccountID, req.Code, req.NewPassword); err != nil {
		response.Error(c, auth.ToAppErr(err))
		return
	}
	response.Success(c, gin.H{"must_change_password": false})
}

type supplierRebindPhoneRequest struct {
	OldCode  string `json:"old_code"`
	NewPhone string `json:"new_phone"`
	NewCode  string `json:"new_code"`
}

func (h *SupplierSecurityHandler) rebindPhone(c *gin.Context) {
	op := middleware.OperatorFrom(c)
	if op == nil || op.OperatorType != "SUPPLIER" || op.AccountID <= 0 {
		response.Error(c, apperr.ErrUnauthorized)
		return
	}
	var req supplierRebindPhoneRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Error(c, apperr.ErrInvalidParams)
		return
	}
	if err := h.authSvc.RebindPhone(c.Request.Context(), op.AccountID, req.OldCode, req.NewPhone, req.NewCode); err != nil {
		response.Error(c, auth.ToAppErr(err))
		return
	}
	response.Success(c, gin.H{"phone": auth.NormalizeMobile(req.NewPhone)})
}

func (h *SupplierSecurityHandler) removePhone(c *gin.Context) {
	op := middleware.OperatorFrom(c)
	if op == nil || op.OperatorType != "SUPPLIER" || op.AccountID <= 0 {
		response.Error(c, apperr.ErrUnauthorized)
		return
	}
	if err := h.authSvc.RemovePhone(c.Request.Context(), op.AccountID); err != nil {
		response.Error(c, auth.ToAppErr(err))
		return
	}
	response.Success(c, gin.H{"removed": true})
}
