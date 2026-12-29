// Package api 的 subject_platform_account.go：企业（供应商/客户）四平台多账号关联接口（0.4.5 需求 3.2）。
//
// 四个实际生产平台：TokenHub 国内、TokenHub 国外、TokenMall、SuperToken。
// 同一平台允许登记 0 到多个不同账号；同平台、同类企业当前有效标识唯一（保留原大小写）。
// 手工录入默认 UNVERIFIED（不代表已核验），移除走软删不删生产平台真实账号。
package api

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"model_bss/internal/api/middleware"
	"model_bss/internal/infra/supplypg"
	"model_bss/pkg/apperr"
	"model_bss/pkg/response"
)

// SubjectPlatformAccountDTO 对外的一条四平台账号关联记录。
type SubjectPlatformAccountDTO struct {
	ID                 string `json:"id"`
	SubjectType        string `json:"subject_type"`
	SubjectID          string `json:"subject_id"`
	Platform           string `json:"platform"`
	Identifier         string `json:"identifier"`
	VerificationStatus string `json:"verification_status"`
	CreatedAt          string `json:"created_at,omitempty"`
	UpdatedAt          string `json:"updated_at,omitempty"`
}

func buildSubjectPlatformAccountDTO(item supplypg.SubjectPlatformAccount) SubjectPlatformAccountDTO {
	dto := SubjectPlatformAccountDTO{
		ID:                 strconv.FormatInt(item.ID, 10),
		SubjectType:        item.SubjectType,
		SubjectID:          strconv.FormatInt(item.SubjectID, 10),
		Platform:           item.Platform,
		Identifier:         item.Identifier,
		VerificationStatus: item.VerificationStatus,
	}
	if !item.CreatedAt.IsZero() {
		dto.CreatedAt = item.CreatedAt.UTC().Format(time.RFC3339)
	}
	if !item.UpdatedAt.IsZero() {
		dto.UpdatedAt = item.UpdatedAt.UTC().Format(time.RFC3339)
	}
	return dto
}

// SubjectPlatformAccountService 四平台账号关联读写服务（供应商与客户共用）。
type SubjectPlatformAccountService struct {
	store *supplypg.SubjectPlatformAccountStore
}

// NewSubjectPlatformAccountService 构造。
func NewSubjectPlatformAccountService(store *supplypg.SubjectPlatformAccountStore) *SubjectPlatformAccountService {
	if store == nil {
		return nil
	}
	return &SubjectPlatformAccountService{store: store}
}

// List 查询某主体全部有效关联。
func (s *SubjectPlatformAccountService) List(ctx context.Context, subjectType string, subjectID int64) ([]SubjectPlatformAccountDTO, error) {
	items, err := s.store.List(ctx, subjectType, subjectID)
	if err != nil {
		return nil, err
	}
	out := make([]SubjectPlatformAccountDTO, 0, len(items))
	for _, item := range items {
		out = append(out, buildSubjectPlatformAccountDTO(item))
	}
	return out, nil
}

// SaveAll 原子保存某主体的生产平台关联（新增/修改/移除 + 二次查重 + 操作留痕）。
func (s *SubjectPlatformAccountService) SaveAll(
	ctx context.Context,
	subjectType string,
	subjectID int64,
	items []supplypg.SubjectPlatformAccountItem,
	staffID int64,
	requestID string,
) ([]SubjectPlatformAccountDTO, error) {
	saved, err := s.store.SaveAll(ctx, subjectType, subjectID, items, staffID, requestID)
	if err != nil {
		return nil, err
	}
	out := make([]SubjectPlatformAccountDTO, 0, len(saved))
	for _, item := range saved {
		out = append(out, buildSubjectPlatformAccountDTO(item))
	}
	return out, nil
}

func writeSubjectPlatformAccountError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, supplypg.ErrPlatformAccountTaken),
		errors.Is(err, supplypg.ErrPlatformAccountDuplicateInBatch):
		response.Error(c, apperr.New(apperr.ErrConflict.Code, err.Error(), 409))
	case errors.Is(err, supplypg.ErrPlatformAccountNotFound):
		response.Error(c, apperr.New(apperr.ErrNotFound.Code, err.Error(), 404))
	case errors.Is(err, supplypg.ErrPlatformAccountInvalidSubject),
		errors.Is(err, supplypg.ErrPlatformAccountInvalidPlatform),
		errors.Is(err, supplypg.ErrPlatformAccountIdentifierEmpty),
		errors.Is(err, supplypg.ErrPlatformAccountIdentifierTooLong):
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, err.Error(), 400))
	default:
		response.Error(c, apperr.ErrSystem)
	}
}

type subjectPlatformAccountHandler struct {
	svc         *SubjectPlatformAccountService
	subjectType string
}

func (h *subjectPlatformAccountHandler) subjectID(c *gin.Context) (int64, bool) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.Error(c, apperr.ErrInvalidParams)
		return 0, false
	}
	return id, true
}

func (h *subjectPlatformAccountHandler) list(c *gin.Context) {
	subjectID, ok := h.subjectID(c)
	if !ok {
		return
	}
	list, err := h.svc.List(c.Request.Context(), h.subjectType, subjectID)
	if err != nil {
		writeSubjectPlatformAccountError(c, err)
		return
	}
	response.Success(c, gin.H{"list": list})
}

type savePlatformAccountRowRequest struct {
	ID         string `json:"id"`
	Platform   string `json:"platform"`
	Identifier string `json:"identifier"`
}

type savePlatformAccountsRequest struct {
	Items []savePlatformAccountRowRequest `json:"items"`
}

func (h *subjectPlatformAccountHandler) save(c *gin.Context) {
	subjectID, ok := h.subjectID(c)
	if !ok {
		return
	}
	op := middleware.OperatorFrom(c)
	if op == nil {
		response.Error(c, apperr.ErrUnauthorized)
		return
	}
	var req savePlatformAccountsRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "请求体格式不正确", 400))
		return
	}
	items := make([]supplypg.SubjectPlatformAccountItem, 0, len(req.Items))
	for _, row := range req.Items {
		var rowID int64
		if trimmedID := strings.TrimSpace(row.ID); trimmedID != "" {
			parsed, err := strconv.ParseInt(trimmedID, 10, 64)
			if err != nil || parsed <= 0 {
				response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "平台账号记录 ID 非法", 400))
				return
			}
			rowID = parsed
		}
		items = append(items, supplypg.SubjectPlatformAccountItem{
			ID:         rowID,
			Platform:   row.Platform,
			Identifier: row.Identifier,
		})
	}
	list, err := h.svc.SaveAll(c.Request.Context(), h.subjectType, subjectID, items, op.StaffID, requestIDOf(c))
	if err != nil {
		writeSubjectPlatformAccountError(c, err)
		return
	}
	result := gin.H{"list": list}
	middleware.SetIdempotencyResult(c, result)
	response.Success(c, result)
}
