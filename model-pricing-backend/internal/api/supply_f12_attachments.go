package api

import (
	"encoding/base64"
	"mime"
	"net/http"
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"
	"model_bss/internal/api/middleware"
	"model_bss/internal/domain/supply"
	"model_bss/pkg/apperr"
	"model_bss/pkg/response"
)

const f12AttachmentRequestMaxBytes = 3 << 20

// f12AttachmentFileIDPattern 与 supplyfiles 侧同一形状（契约测试锁住两边一致）：
// contracts/YYYY/MM/<32hex>[.ext]，扩展名 1–8 位小写字母数字。
var f12AttachmentFileIDPattern = regexp.MustCompile(`^contracts/\d{4}/\d{2}/[a-f0-9]{32}(\.(pdf|doc|docx|png|jpe?g))?$`)

type supplyF12AttachmentHandler struct{ service SupplyF12AttachmentService }

type f12AttachmentUploadRequest struct {
	SubjectType          string `json:"subject_type"`
	SubjectID            string `json:"subject_id"`
	Purpose              string `json:"purpose"`
	SourceFlowID         string `json:"source_flow_id"`
	SourceModuleKey      string `json:"source_module_key"`
	ExpectedFlowRevision string `json:"expected_flow_revision"`
	FileName             string `json:"file_name"`
	ContentBase64        string `json:"content_base64"`
	Reason               string `json:"reason"`
}

func (h *supplyF12AttachmentHandler) upload(c *gin.Context) {
	if h == nil || h.service == nil {
		// 附件服务只有配置了存储目录才会装配（MODEL_BSS_F12_ATTACHMENT_STORE_DIR）。
		// 之前这里统一回 503「服务暂时不可用」，排查时看不出是配置缺了还是代码坏了，
		// 所以这里直接说清楚缺什么。
		response.Error(c, apperr.New(apperr.ErrSystem.Code,
			"附件存储未配置（MODEL_BSS_F12_ATTACHMENT_STORE_DIR），暂时无法上传附件", 503))
		return
	}
	if _, err := supplyQuery(c); err != nil {
		supplyHTTPError(c, err)
		return
	}
	var req f12AttachmentUploadRequest
	if err := decodeSupplyRequestLimit(c, &req, []string{"subject_type", "subject_id", "purpose", "file_name", "content_base64", "reason"}, f12AttachmentRequestMaxBytes); err != nil {
		supplyHTTPError(c, err)
		return
	}
	expectedFlowRevision, err := f12ExpectedFlowRevision(req.SourceFlowID, req.SourceModuleKey, req.ExpectedFlowRevision)
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	content, err := base64.StdEncoding.Strict().DecodeString(req.ContentBase64)
	if err != nil || len(content) == 0 || len(content) > supply.F12AttachmentMaxFileBytes {
		supplyHTTPError(c, &supply.FieldError{Path: "file", Reason: "invalid file encoding or size exceeds 2 MiB"})
		return
	}
	meta, err := supplyWriteMeta(c, strings.TrimSpace(req.Reason))
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	result, err := h.service.Upload(c.Request.Context(), meta, supply.F12AttachmentUploadCommand{
		SubjectType: req.SubjectType, SubjectID: req.SubjectID, Purpose: req.Purpose,
		SourceFlowID: req.SourceFlowID, SourceModuleKey: req.SourceModuleKey, ExpectedFlowRevision: expectedFlowRevision,
		FileName: req.FileName, Content: content,
	})
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	if result == nil || result.ID == "" || result.SubjectType != req.SubjectType || result.SubjectID != req.SubjectID || result.Purpose != req.Purpose || result.UploadedBy != meta.ActorID || result.Size != len(content) {
		supplyHTTPError(c, supply.ErrReadContract)
		return
	}
	middleware.SetIdempotencyResult(c, result)
	response.Success(c, result)
}

func (h *supplyF12AttachmentHandler) download(c *gin.Context) {
	if h == nil || h.service == nil {
		supplyHTTPError(c, supply.ErrDependencyUnavailable)
		return
	}
	values, err := supplyQuery(c, "subject_type", "subject_id", "purpose")
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	// 路由是 *fileID（wildcard），gin 给的值带前导 "/"；file_id 本身是
	// contracts/YYYY/MM/<hex>.<ext> 这种含斜杠的 key，去掉前导斜杠再校验。
	fileID := strings.TrimPrefix(c.Param("fileID"), "/")
	if !f12AttachmentFileIDPattern.MatchString(fileID) {
		supplyHTTPError(c, supply.ErrNotFound)
		return
	}
	file, err := h.service.Download(c.Request.Context(), supplyActor(c), values.Get("subject_type"), values.Get("subject_id"), fileID, values.Get("purpose"))
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	if file == nil || file.ID != fileID || file.Size != len(file.Content) || file.Size < 1 || file.Size > supply.F12AttachmentMaxFileBytes || file.Name == "" || strings.ContainsAny(file.Name, `/\\`) {
		supplyHTTPError(c, supply.ErrReadContract)
		return
	}
	switch file.ContentType {
	case "application/pdf", "image/png", "image/jpeg", "application/msword", "application/vnd.openxmlformats-officedocument.wordprocessingml.document":
	default:
		supplyHTTPError(c, supply.ErrReadContract)
		return
	}
	disposition := mime.FormatMediaType("attachment", map[string]string{"filename": file.Name})
	if disposition == "" {
		supplyHTTPError(c, supply.ErrReadContract)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Disposition", disposition)
	c.Data(http.StatusOK, file.ContentType, file.Content)
}
