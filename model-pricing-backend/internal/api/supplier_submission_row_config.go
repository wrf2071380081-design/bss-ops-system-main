package api

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"model_bss/internal/api/middleware"
	tpdomain "model_bss/internal/domain/testplatform"
	"model_bss/internal/infra/supplypg"
	"model_bss/pkg/apperr"
	"model_bss/pkg/response"
)

type submissionRowConfigRequest struct {
	StandardModelID  string `json:"standard_model_id"`
	InterfaceModelID string `json:"interface_model_id"`
	BaseURL          string `json:"base_url"`
	APIKey           string `json:"api_key"`
	Coefficient      string `json:"coefficient"`
	ResourceType     string `json:"resource_type"`
	Region           string `json:"region"`
}

var submissionMultiplierInput = regexp.MustCompile(`^(?:[01](?:\.[0-9]{1,4})?|\.[0-9]{1,4})$`)

func parseDraftSubmissionMultiplier(raw string) (string, bool) {
	value := strings.TrimSpace(raw)
	if !submissionMultiplierInput.MatchString(value) {
		return "", false
	}
	amount, err := decimal.NewFromString(value)
	if err != nil || amount.GreaterThan(decimal.NewFromInt(1)) {
		return "", false
	}
	// Keep the input's decimal scale until formal submission.
	return amount.StringFixed(-amount.Exponent()), true
}

func rowConfigInvalid(c *gin.Context, message string) {
	response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, message, apperr.ErrInvalidParams.Status))
}

func (h *supplierSubmissionHandler) saveRowConfig(c *gin.Context) {
	supplierID, ok := h.supplierID(c)
	if !ok {
		return
	}
	clientRowID, err := uuid.Parse(c.Param("rowKey"))
	if err != nil || clientRowID == uuid.Nil {
		rowConfigInvalid(c, "模型行标识无效")
		return
	}
	var body submissionRowConfigRequest
	if err := c.ShouldBindJSON(&body); err != nil {
		rowConfigInvalid(c, "模型行配置格式无效")
		return
	}
	node, ready := h.modelSubmissionDeploymentNode(c, supplierID)
	if !ready {
		return
	}
	body.Region = node
	row, issue := body.parse(false)
	if issue != "" {
		rowConfigInvalid(c, issue)
		return
	}
	row.ClientRowID = clientRowID.String()
	accountID := middleware.OperatorFrom(c).AccountID
	id, err := h.svc.store.SaveRowConfig(c.Request.Context(), supplierID, accountID, row)
	if err != nil {
		writeSubmissionError(c, err)
		return
	}
	response.Success(c, gin.H{"id": strconv.FormatInt(id, 10), "protocols": row.Protocols})
}

func (body submissionRowConfigRequest) parse(existing bool) (row supplypg.SubmissionRowConfigInput, issue string) {
	modelID, err := positiveID(strings.TrimSpace(body.StandardModelID))
	if err != nil {
		return row, "请选择标准模型"
	}
	coefficient, ok := parseDraftSubmissionMultiplier(body.Coefficient)
	if !ok {
		return row, "供货报价倍率须在 0 至 1 之间，最多四位小数"
	}
	row = supplypg.SubmissionRowConfigInput{
		StandardModelID: modelID, Coefficient: coefficient,
		InterfaceModelID: strings.TrimSpace(body.InterfaceModelID),
		BaseURL:          strings.TrimSpace(body.BaseURL), APIKey: strings.TrimSpace(body.APIKey),
		ResourceType: strings.TrimSpace(body.ResourceType), Region: strings.TrimSpace(body.Region),
	}
	switch {
	case row.InterfaceModelID == "" || utf8.RuneCountInString(row.InterfaceModelID) > 128:
		return row, "接口模型 ID 必填，最多 128 个字符"
	case len(row.BaseURL) > 512 || !validTestBaseURL(row.BaseURL):
		return row, "请填写有效的 Base URL"
	case (!existing && row.APIKey == "") || len(row.APIKey) > 512:
		return row, "API Key 必填，最多 512 字节"
	case row.ResourceType != "" && !supplypg.ValidSubmissionResourceType(row.ResourceType):
		return row, "资源类型只支持官 Key、官转、号池或自部署"
	case row.Region != "CN" && row.Region != "OVERSEAS":
		return row, "请选择部署节点"
	}
	return row, ""
}

func (h *supplierSubmissionHandler) deleteRowConfig(c *gin.Context) {
	supplierID, ok := h.supplierID(c)
	if !ok {
		return
	}
	clientRowID, err := uuid.Parse(c.Param("rowKey"))
	if err != nil || clientRowID == uuid.Nil {
		rowConfigInvalid(c, "模型行标识无效")
		return
	}
	if err := h.svc.store.DeleteRowConfig(c.Request.Context(), supplierID, clientRowID.String()); err != nil {
		writeSubmissionError(c, err)
		return
	}
	response.Success(c, gin.H{})
}

func (h *supplierSubmissionHandler) deleteAttachedRowConfig(c *gin.Context) {
	supplierID, ok := h.supplierID(c)
	if !ok {
		return
	}
	submissionID, submissionErr := positiveID(c.Param("id"))
	rowID, rowErr := positiveID(c.Param("rowId"))
	expectedRevision, revisionErr := positiveID(c.Query("expected_revision"))
	if submissionErr != nil || rowErr != nil || revisionErr != nil {
		rowConfigInvalid(c, "申报单、模型行或版本无效")
		return
	}
	revision, err := h.svc.store.DeleteAttachedRowConfig(c.Request.Context(), supplierID, submissionID, rowID, expectedRevision)
	if err != nil {
		writeSubmissionError(c, err)
		return
	}
	response.Success(c, gin.H{"revision": strconv.FormatInt(revision, 10)})
}

func (h *supplierSubmissionHandler) getRowConfig(c *gin.Context) {
	supplierID, ok := h.supplierID(c)
	if !ok {
		return
	}
	key, err := uuid.Parse(c.Param("rowKey"))
	if err != nil || key == uuid.Nil {
		rowConfigInvalid(c, "模型行标识无效")
		return
	}
	row, region, err := h.svc.store.RowConfig(c.Request.Context(), supplierID, key.String())
	if err != nil {
		writeSubmissionError(c, err)
		return
	}
	response.Success(c, gin.H{
		"id": strconv.FormatInt(row.ID, 10), "client_row_id": row.ClientRowID, "region": region,
		"standard_model_id": strconv.FormatInt(row.StandardModelID, 10), "standard_model_name": row.StandardModelName,
		"official_id": row.OfficialID, "interface_model_id": row.SupplierModelName, "base_url": row.TestBaseURL,
		"test_api_key_configured": row.APIKeyConfigured, "coefficient": row.Coefficient, "resource_type": row.ResourceType,
		"protocols": row.Protocols,
	})
}

func (h *supplierSubmissionHandler) getRowConfigAPIKey(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	supplierID, ok := h.supplierID(c)
	if !ok {
		return
	}
	rowKey, err := uuid.Parse(c.Param("rowKey"))
	if err != nil || rowKey == uuid.Nil {
		rowConfigInvalid(c, "模型行标识无效")
		return
	}
	key, err := h.svc.store.RowConfigAPIKey(c.Request.Context(), supplierID, rowKey.String())
	if err != nil {
		writeSubmissionError(c, err)
		return
	}
	response.Success(c, gin.H{"api_key": key})
}

func (h *supplierSubmissionHandler) saveConfiguredDraft(c *gin.Context, supplierID, id, expected int64, region string, body submissionWrite) {
	if len(body.Rows) == 0 {
		rowConfigInvalid(c, "至少需要一行模型")
		return
	}
	rows := make([]supplypg.SubmissionRowConfigInput, 0, len(body.Rows))
	seenKeys := map[string]bool{}
	seenIDs := map[int64]bool{}
	var protocolCatalog []tpdomain.Protocol
	for i, item := range body.Rows {
		invalid := func(reason string) { rowConfigInvalid(c, fmt.Sprintf("第 %d 行：%s", i+1, reason)) }
		if item.TestConfigGroupID != "" {
			invalid("新版申报请直接填写 Base URL 和 API Key")
			return
		}
		var rowID int64
		if item.ID != "" {
			parsed, err := positiveID(item.ID)
			if err != nil || id == 0 {
				invalid("模型行 ID 无效")
				return
			}
			rowID = parsed
		}
		if item.TestBaseURL == "" {
			item.TestBaseURL = item.BaseURL
		}
		if item.TestAPIKey == "" {
			item.TestAPIKey = item.APIKey
		}
		config := submissionRowConfigRequest{StandardModelID: item.StandardModelID, InterfaceModelID: item.InterfaceModelID,
			BaseURL: item.TestBaseURL, APIKey: item.TestAPIKey, Coefficient: item.Coefficient, ResourceType: item.ResourceType, Region: region}
		row, issue := config.parse(rowID != 0)
		if issue != "" {
			invalid(issue)
			return
		}
		row.ID = rowID
		row.ParticipateTest = item.ParticipateTest
		if item.Protocols != nil {
			if protocolCatalog == nil {
				protocolCatalog = tpdomain.BuiltinProtocols()
				if h.protocolCatalog != nil {
					protocolCatalog, _ = h.protocolCatalog.List(c.Request.Context())
				}
			}
			protocols := protocolInputsToDomain(*item.Protocols)
			if err := tpdomain.ValidateProtocols(protocols, protocolCatalog); err != nil {
				invalid(err.Error())
				return
			}
			row.Protocols = tpdomain.NormalizeProtocols(protocols)
		}
		if item.ClientRowID != "" {
			key, err := uuid.Parse(item.ClientRowID)
			if err != nil || key == uuid.Nil {
				invalid("模型行标识无效")
				return
			}
			row.ClientRowID = key.String()
		} else if rowID == 0 {
			row.ClientRowID = uuid.NewString()
		}
		if (row.ID != 0 && seenIDs[row.ID]) || (row.ClientRowID != "" && seenKeys[row.ClientRowID]) {
			invalid("模型行标识重复")
			return
		}
		seenKeys[row.ClientRowID] = true
		seenIDs[row.ID] = true
		rows = append(rows, row)
	}
	saved, err := h.svc.store.SaveConfiguredDraft(c.Request.Context(), supplierID, middleware.OperatorFrom(c).AccountID, id, expected, region, strings.TrimSpace(body.Reason), rows)
	if err != nil {
		writeSubmissionError(c, err)
		return
	}
	h.respondWithDTO(c, supplierID, saved)
}
