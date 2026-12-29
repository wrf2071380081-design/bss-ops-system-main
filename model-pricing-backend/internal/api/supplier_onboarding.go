package api

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"path"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"model_bss/internal/api/middleware"
	"model_bss/internal/domain/auth"
	"model_bss/internal/infra/supplyfiles"
	"model_bss/pkg/apperr"
	"model_bss/pkg/response"
)

const (
	onboardingMaxProofs     = 10
	onboardingMaxProofBytes = 10 << 20 // 单份企业证明上限 10 MB，与账户设置一致
)

// supplierProofInput 开户时上传的一份企业证明（base64）。
type supplierProofInput struct {
	FileName      string `json:"file_name"`
	ContentBase64 string `json:"content_base64"`
}

// saveOnboardingProofs 校验并落盘全部企业证明；任一失败则清理已写入文件后返回错误。
func saveOnboardingProofs(ctx context.Context, uploadDir string, objects *supplyfiles.COSObjectStore, inputs []supplierProofInput) ([]auth.SupplierProofFile, error) {
	if len(inputs) == 0 {
		return nil, auth.ErrProofRequired
	}
	if len(inputs) > onboardingMaxProofs {
		return nil, apperr.New(apperr.ErrInvalidParams.Code, fmt.Sprintf("单次最多上传 %d 份企业证明", onboardingMaxProofs), 400)
	}
	if objects == nil && strings.TrimSpace(uploadDir) == "" {
		uploadDir = "var/uploads"
	}

	saved := make([]auth.SupplierProofFile, 0, len(inputs))
	for _, in := range inputs {
		fileName := strings.TrimSpace(in.FileName)
		if fileName == "" || strings.ContainsAny(fileName, `/\`) {
			cleanupOnboardingProofs(ctx, uploadDir, objects, saved)
			return nil, errLicenseMissing
		}
		ext := strings.ToLower(path.Ext(fileName))
		if _, allowed := licenseExts[ext]; !allowed {
			cleanupOnboardingProofs(ctx, uploadDir, objects, saved)
			return nil, errLicenseType
		}
		rawB64 := strings.TrimSpace(in.ContentBase64)
		if rawB64 == "" {
			cleanupOnboardingProofs(ctx, uploadDir, objects, saved)
			return nil, errLicenseMissing
		}
		content, err := base64.StdEncoding.DecodeString(rawB64)
		if err != nil || len(content) == 0 {
			cleanupOnboardingProofs(ctx, uploadDir, objects, saved)
			return nil, errLicenseMissing
		}
		if len(content) > onboardingMaxProofBytes {
			cleanupOnboardingProofs(ctx, uploadDir, objects, saved)
			return nil, errLicenseTooLarge
		}

		stored := fmt.Sprintf("%d-%s%s", time.Now().UnixNano(), uuid.NewString()[:8], ext)
		var fileRef string
		if objects != nil {
			key := path.Join("licenses", "onboarding", stored)
			if putErr := objects.Put(ctx, key, content, licenseContentTypes[ext]); putErr != nil {
				cleanupOnboardingProofs(ctx, uploadDir, objects, saved)
				return nil, apperr.ErrSystem
			}
			fileRef = key
		} else {
			dir := path.Join("supplier-license", "onboarding")
			absDir := path.Join(uploadDir, dir)
			if mkErr := os.MkdirAll(absDir, 0o755); mkErr != nil {
				cleanupOnboardingProofs(ctx, uploadDir, objects, saved)
				return nil, apperr.ErrSystem
			}
			if writeErr := os.WriteFile(path.Join(absDir, stored), content, 0o600); writeErr != nil {
				cleanupOnboardingProofs(ctx, uploadDir, objects, saved)
				return nil, apperr.ErrSystem
			}
			fileRef = path.Join(dir, stored)
		}
		saved = append(saved, auth.SupplierProofFile{Name: fileName, FileRef: fileRef})
	}
	return saved, nil
}

// cleanupOnboardingProofs 回滚清理已落盘的孤儿证明文件。
func cleanupOnboardingProofs(ctx context.Context, uploadDir string, objects *supplyfiles.COSObjectStore, proofs []auth.SupplierProofFile) {
	if objects == nil && strings.TrimSpace(uploadDir) == "" {
		uploadDir = "var/uploads"
	}
	for _, p := range proofs {
		if p.FileRef == "" {
			continue
		}
		if objects != nil {
			_ = objects.Delete(ctx, p.FileRef)
		} else {
			_ = os.Remove(path.Join(uploadDir, p.FileRef))
		}
	}
}

func writeProofOrAuthError(c *gin.Context, err error) {
	if writeSubjectDedupError(c, err) {
		return
	}
	if ae, ok := err.(apperr.Error); ok {
		response.Error(c, ae)
		return
	}
	response.Error(c, auth.ToAppErr(err))
}

// SupplierRegisterHandlerWithStorage 返回 POST /api/supplier/auth/register（0.4.5 需求 2.1）。
func SupplierRegisterHandlerWithStorage(svc *auth.Service, uploadDir string, objects *supplyfiles.COSObjectStore) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req SupplierRegisterRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			response.Error(c, apperr.ErrInvalidParams)
			return
		}
		if !req.Agreement {
			response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "请先勾选确认已知悉相关规则", 400))
			return
		}
		proofs, err := saveOnboardingProofs(c.Request.Context(), uploadDir, objects, req.Proofs)
		if err != nil {
			writeProofOrAuthError(c, err)
			return
		}
		creditCode := strings.TrimSpace(req.CreditCode)
		if creditCode == "" {
			creditCode = strings.TrimSpace(req.RegistrationNo)
		}
		res, err := svc.RegisterSupplier(c.Request.Context(), auth.SupplierRegisterInput{
			Phone:               req.Mobile,
			Code:                req.Code,
			Password:            req.Password,
			CompanyName:         req.CompanyName,
			RegistrationCountry: req.RegistrationCountry,
			DeploymentNode:      req.DeploymentNode,
			CreditCode:          creditCode,
			Contact:             req.Contact,
			ContactTitle:        req.ContactTitle,
			Proofs:              proofs,
		})
		if err != nil {
			cleanupOnboardingProofs(c.Request.Context(), uploadDir, objects, proofs)
			writeProofOrAuthError(c, err)
			return
		}
		response.Success(c, res)
	}
}

// internalSupplierOnboardOTPRequest 内部经授权代开户发验证码请求。
type internalSupplierOnboardOTPRequest struct {
	Phone string `json:"phone"`
}

// InternalSupplierOnboardOTPHandler 返回 POST /api/internal/supplier-entities/otp/send。
// 仅已登录内部员工可调用，用于向供应商联系人手机号发送开户验证码。
func InternalSupplierOnboardOTPHandler(otp *auth.OTPService) gin.HandlerFunc {
	return func(c *gin.Context) {
		if otp == nil {
			response.Error(c, apperr.ErrSMSUnavailable)
			return
		}
		var req internalSupplierOnboardOTPRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			response.Error(c, apperr.ErrInvalidParams)
			return
		}
		phone := auth.NormalizeMobile(req.Phone)
		if phone == "" {
			response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "请输入正确的手机号", 400))
			return
		}
		retryAfter, err := otp.Send(c.Request.Context(), phone, auth.OTPSceneInternalOnboard, c.ClientIP())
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

// internalSupplierOnboardRequest 内部新增供应商并一并开户请求体（0.4.5 需求 2.1）。
type internalSupplierOnboardRequest struct {
	Name                string               `json:"name"`
	RegistrationCountry string               `json:"registration_country"`
	RegistrationNo      string               `json:"registration_no"`
	DeploymentNode      string               `json:"deployment_node"`
	InternalRemark      string               `json:"internal_remark"`
	Contact             string               `json:"contact"`
	ContactTitle        string               `json:"contact_title"`
	Phone               string               `json:"phone"`
	Code                string               `json:"code"`
	Proofs              []supplierProofInput `json:"proofs"`
	AuthConfirmed       bool                 `json:"auth_confirmed"`
}

// internalSupplierOnboardDTO 内部开户成功响应（initial_password 仅此次一次性返回）。
type internalSupplierOnboardDTO struct {
	ID                  string    `json:"id"`
	AccountID           string    `json:"account_id"`
	Name                string    `json:"name"`
	RegistrationCountry string    `json:"registration_country"`
	RegistrationNo      string    `json:"registration_no"`
	DeploymentNode      string    `json:"deployment_node"`
	SubjectAttribute    string    `json:"subject_attribute"`
	SettlementCurrency  string    `json:"settlement_currency"`
	TaxRate             *string   `json:"tax_rate"`
	InternalRemark      string    `json:"internal_remark"`
	Contact             string    `json:"contact"`
	ContactTitle        string    `json:"contact_title"`
	LoginID             string    `json:"login_id"`
	Phone               string    `json:"phone"`
	InitialPassword     string    `json:"initial_password"`
	MustChangePassword  bool      `json:"must_change_password"`
	AuthConfirmed       bool      `json:"auth_confirmed"`
	AuthOperatorID      string    `json:"auth_operator_id"`
	AuthOperatorName    string    `json:"auth_operator_name"`
	AuthConfirmedAt     time.Time `json:"auth_confirmed_at"`
}

// InternalSupplierOnboardHandler 返回 POST /api/internal/supplier-entities（0.4.5 需求 2.1：内部新增供应商一并开户）。
func InternalSupplierOnboardHandler(svc *auth.Service, uploadDir string, objects *supplyfiles.COSObjectStore) gin.HandlerFunc {
	return func(c *gin.Context) {
		op := middleware.OperatorFrom(c)
		if op == nil || op.StaffID <= 0 {
			response.Error(c, apperr.ErrUnauthorized)
			return
		}
		var req internalSupplierOnboardRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			response.Error(c, apperr.ErrInvalidParams)
			return
		}
		if !req.AuthConfirmed {
			response.Error(c, auth.ToAppErr(auth.ErrAuthConfirmationRequired))
			return
		}
		proofs, err := saveOnboardingProofs(c.Request.Context(), uploadDir, objects, req.Proofs)
		if err != nil {
			writeProofOrAuthError(c, err)
			return
		}
		res, err := svc.OnboardSupplierByInternal(c.Request.Context(), auth.SupplierRegisterInput{
			Phone:               req.Phone,
			Code:                req.Code,
			CompanyName:         req.Name,
			RegistrationCountry: req.RegistrationCountry,
			DeploymentNode:      req.DeploymentNode,
			CreditCode:          req.RegistrationNo,
			Contact:             req.Contact,
			ContactTitle:        req.ContactTitle,
			InternalRemark:      req.InternalRemark,
			Proofs:              proofs,
			AuthConfirmed:       req.AuthConfirmed,
			AuthOperatorID:      op.StaffID,
		})
		if err != nil {
			cleanupOnboardingProofs(c.Request.Context(), uploadDir, objects, proofs)
			writeProofOrAuthError(c, err)
			return
		}
		dto := internalSupplierOnboardDTO{
			ID:                  fmt.Sprintf("%d", res.SupplierID),
			AccountID:           fmt.Sprintf("%d", res.AccountID),
			Name:                res.Name,
			RegistrationCountry: res.RegistrationCountry,
			RegistrationNo:      res.RegistrationNo,
			DeploymentNode:      res.DeploymentNode,
			SubjectAttribute:    res.SubjectAttribute,
			SettlementCurrency:  res.SettlementCurrency,
			TaxRate:             res.TaxRate,
			InternalRemark:      res.InternalRemark,
			Contact:             res.Contact,
			ContactTitle:        res.ContactTitle,
			LoginID:             res.LoginID,
			Phone:               res.Phone,
			InitialPassword:     res.InitialPassword,
			MustChangePassword:  res.MustChangePassword,
			AuthConfirmed:       res.AuthConfirmed,
			AuthOperatorID:      fmt.Sprintf("%d", res.AuthOperatorID),
			AuthOperatorName:    res.AuthOperatorName,
			AuthConfirmedAt:     res.AuthConfirmedAt,
		}
		middleware.SetIdempotencyResult(c, dto)
		response.Success(c, dto)
	}
}
