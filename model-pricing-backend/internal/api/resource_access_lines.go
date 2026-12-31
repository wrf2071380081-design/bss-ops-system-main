package api

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"model_bss/internal/api/middleware"
	"model_bss/internal/domain/supply"
	tp "model_bss/internal/domain/testplatform"
	"model_bss/internal/infra/supplypg"
	"model_bss/internal/infra/supplysecurity"
	"model_bss/pkg/apperr"
	"model_bss/pkg/response"
)

type resourceAccessLineHandler struct {
	store   *supplypg.ResourceAccessLineStore
	starter TestJobStarter
	catalog *TestPlatformProtocolHandler
	urls    supply.FormalURLPolicy
	sealer  cipher.AEAD
	testKey []byte
}

func NewResourceAccessLineHandler(store *supplypg.ResourceAccessLineStore, starter TestJobStarter, catalog ProtocolCatalogPort, encodedKey string) (*resourceAccessLineHandler, error) {
	h := &resourceAccessLineHandler{
		store: store, starter: starter, catalog: NewTestPlatformProtocolHandler(catalog),
		urls: supplysecurity.NewFormalURLPolicy(nil),
	}
	if encodedKey == "" {
		return h, nil
	}
	key, err := base64.StdEncoding.DecodeString(encodedKey)
	if err != nil || len(key) != 32 {
		return nil, errors.New("resource_access_key must be a base64-encoded 32-byte key")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	h.sealer, err = cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	derive := hmac.New(sha256.New, key)
	derive.Write([]byte("bss:resource-access:connectivity:v1"))
	h.testKey = derive.Sum(nil)
	return h, nil
}

type accessLineInput struct {
	Name      string        `json:"name"`
	Model     string        `json:"supplier_model_id"`
	BaseURL   string        `json:"base_url"`
	APIKey    string        `json:"api_key"`
	Protocols []tp.Protocol `json:"protocols"`
}

type accessLineSaveRequest struct {
	accessLineInput
	TestJobID string `json:"test_job_id"`
}

func accessLineIDs(c *gin.Context) (string, string, error) {
	resourceID := c.Param("id")
	if _, err := planPositiveID(resourceID); err != nil {
		return "", "", err
	}
	return resourceID, strconv.FormatInt(middleware.OperatorFrom(c).StaffID, 10), nil
}

func (h *resourceAccessLineHandler) list(c *gin.Context) {
	resourceID, actorID, err := accessLineIDs(c)
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	ctx := c.Request.Context()
	target, err := h.store.Target(ctx, resourceID, actorID)
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	lines, err := h.store.List(ctx, resourceID, actorID)
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	deleted, err := h.store.Deleted(ctx, resourceID)
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	capabilities := gin.H{
		"resource_id": resourceID, "list": lines, "deleted": deleted, "can_manage": target.CanAdd,
		"can_add": target.CanAdd && h.sealer != nil && h.starter != nil, "can_test": target.CanAdd && h.starter != nil,
		"can_set_supply": target.CanSetSupply,
	}
	for i := range lines {
		lines[i].CanCopyKey = target.CanAdd && lines[i].CanCopyKey && (!lines[i].KeyEncrypted || h.sealer != nil)
		lines[i].KeySet = lines[i].KeySet && (!lines[i].KeyEncrypted || h.sealer != nil)
	}
	if target.CanAdd && (h.sealer == nil || h.starter == nil) {
		capabilities["unavailable_reason"] = "线路密钥存储或测试平台尚未配置"
	}
	response.Success(c, capabilities)
}

func (h *resourceAccessLineHandler) testStatus(c *gin.Context) {
	resourceID, actorID, err := accessLineIDs(c)
	if err == nil {
		_, err = planPositiveID(c.Param("jobId"))
	}
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	test, err := h.store.Test(c.Request.Context(), resourceID, c.Param("jobId"), actorID)
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	response.Success(c, test)
}

func (h *resourceAccessLineHandler) validate(c *gin.Context, input *accessLineInput, requireKey bool) string {
	input.Name = strings.TrimSpace(input.Name)
	input.Model = strings.TrimSpace(input.Model)
	input.BaseURL = strings.TrimSpace(input.BaseURL)
	input.APIKey = strings.TrimSpace(input.APIKey)
	for _, field := range []struct {
		name, value string
		max         int
	}{
		{"名称", input.Name, 128},
		{"供货模型 ID", input.Model, 128},
		{"接口地址", input.BaseURL, 512},
		{"API Key", input.APIKey, 4096},
	} {
		if field.name == "API Key" && field.value == "" && !requireKey {
			continue
		}
		if !validAccessLineField(field.value, field.max) {
			return field.name + "未填写或格式不正确"
		}
	}
	items, _ := h.catalog.protocolCatalog(c.Request.Context())
	if err := tp.ValidateProtocols(input.Protocols, items); err != nil {
		return "协议或路径不正确，请核对后重试"
	}
	input.Protocols = tp.NormalizeProtocols(input.Protocols)
	for i, protocol := range input.Protocols {
		if protocol.Path == "" {
			for _, option := range items {
				if option.ID == protocol.ID {
					protocol.Path = option.Path
					input.Protocols[i].Path = option.Path
					break
				}
			}
		}
		if strings.HasPrefix(protocol.Path, "//") || strings.Contains(protocol.Path, "\\") ||
			strings.ContainsFunc(protocol.Path, unicode.IsControl) {
			return "协议路径必须是该接口地址下的路径"
		}
	}
	return ""
}

func validAccessLineField(value string, max int) bool {
	return value != "" && utf8.RuneCountInString(value) <= max && !strings.ContainsFunc(value, unicode.IsControl)
}

func (h *resourceAccessLineHandler) sealKey(resourceID, key string) string {
	sealed := h.sealer.Seal(nil, nil, []byte(key), []byte(resourceID))
	return "v1:" + base64.StdEncoding.EncodeToString(sealed)
}

func (h *resourceAccessLineHandler) fingerprint(resourceID, actorID string, input accessLineInput) string {
	input.Name = ""
	target, _ := json.Marshal(input)
	mac := hmac.New(sha256.New, h.testKey)
	mac.Write([]byte(resourceID + ":" + actorID + ":"))
	mac.Write(target)
	return hex.EncodeToString(mac.Sum(nil))
}

var accessLineFields = []string{"name", "supplier_model_id", "base_url", "api_key", "protocols"}

func (h *resourceAccessLineHandler) startTest(c *gin.Context) {
	resourceID, actorID, err := accessLineIDs(c)
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	if h.sealer == nil || h.starter == nil {
		supplyHTTPError(c, supply.ErrDependencyUnavailable)
		return
	}
	var input accessLineInput
	if err := decodeSupplyRequestLimit(c, &input, accessLineFields, 32768); err != nil {
		supplyHTTPError(c, err)
		return
	}
	if message := h.validate(c, &input, true); message != "" {
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, message, 400))
		return
	}
	ctx := c.Request.Context()
	target, err := h.store.Target(ctx, resourceID, actorID)
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	if !target.CanAdd {
		supplyHTTPError(c, supply.ErrRevisionConflict)
		return
	}
	if err := h.urls.ValidateFormalURL(ctx, input.BaseURL); err != nil {
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "请输入可访问的公网 HTTPS 接口地址", 400))
		return
	}
	params := make(map[string]any)
	if probes := tp.Probes(input.Protocols); len(probes) > 0 {
		params["probes"] = probes
	}
	result, err := h.starter.Start(ctx, tp.CreateCommand{
		ResourceID: resourceID, ActorID: actorID, Category: tp.CategoryProtocolProbe, Owner: target.SupplierName,
		Target: tp.Target{Model: input.Model, BaseURL: input.BaseURL, APIKey: input.APIKey}, Params: params,
		TargetFingerprint: h.fingerprint(resourceID, actorID, input), Source: tp.SourceAccessLineDraft,
		IdempotencyKey: strings.TrimSpace(c.GetHeader("Idempotency-Key")),
	})
	if err != nil {
		writeTestStartError(c, err)
		return
	}
	response.Success(c, gin.H{"job_id": result.LocalJobID})
}

func (h *resourceAccessLineHandler) save(c *gin.Context) {
	resourceID, actorID, err := accessLineIDs(c)
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	if h.sealer == nil {
		supplyHTTPError(c, supply.ErrDependencyUnavailable)
		return
	}
	var req accessLineSaveRequest
	required := append(append([]string{}, accessLineFields...), "test_job_id")
	if err := decodeSupplyRequestLimit(c, &req, required, 32768); err != nil {
		supplyHTTPError(c, err)
		return
	}
	if _, err := planPositiveID(req.TestJobID); err != nil {
		supplyHTTPError(c, err)
		return
	}
	input := req.accessLineInput
	if message := h.validate(c, &input, true); message != "" {
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, message, 400))
		return
	}
	lineID, err := h.store.Save(c.Request.Context(), supplypg.SaveResourceAccessLine{
		ResourceID: resourceID, ActorID: actorID, JobID: req.TestJobID,
		Name: input.Name, Model: input.Model, BaseURL: input.BaseURL, Protocols: input.Protocols,
		SealedKey: h.sealKey(resourceID, input.APIKey), Fingerprint: h.fingerprint(resourceID, actorID, input),
	})
	if errors.Is(err, supply.ErrRevisionConflict) {
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "资源状态已变化，或当前配置没有可用于保存的连通性测试结果", 409))
		return
	}
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	response.Success(c, gin.H{"id": lineID})
}

type accessLineRevision struct {
	ExpectedRevision string `json:"expected_revision"`
}

func (h *resourceAccessLineHandler) retest(c *gin.Context) {
	input, err := accessLineChangeIDs(c)
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	if h.starter == nil {
		supplyHTTPError(c, supply.ErrDependencyUnavailable)
		return
	}
	var req struct {
		accessLineRevision
		Category string `json:"category"`
	}
	if err := decodeSupplyRequestLimit(c, &req, []string{"expected_revision"}, 4096); err != nil {
		supplyHTTPError(c, err)
		return
	}
	if _, err := planPositiveID(req.ExpectedRevision); err != nil {
		supplyHTTPError(c, err)
		return
	}
	category := tp.CategoryProtocolProbe
	params := make(map[string]any)
	switch strings.ToUpper(strings.TrimSpace(req.Category)) {
	case "", "CONNECTIVITY":
	case "STRESS":
		if len(StressTemplateParams) == 0 {
			response.Error(c, apperr.New(apperr.ErrSystem.Code, "压测模板参数未加载", 503))
			return
		}
		category, params = tp.CategoryStress, cloneStressParams()
	default:
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "测试类型只支持连通性测试或压力测试", 400))
		return
	}
	ctx := c.Request.Context()
	resource, err := h.store.Target(ctx, input.ResourceID, input.ActorID)
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	if !resource.CanAdd {
		supplyHTTPError(c, supply.ErrRevisionConflict)
		return
	}
	config, err := h.store.TestTarget(ctx, input.ResourceID, input.LineID, req.ExpectedRevision)
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	baseURL, key := supplypg.CredentialForTest(&supplypg.SupplierTestCredential{BaseURL: config.BaseURL, APIKey: config.SourceKey})
	if config.SealedKey != "" {
		key, err = h.openLineKey(input.ResourceID, config.SealedKey)
		if err != nil {
			supplyHTTPError(c, err)
			return
		}
	}
	if strings.TrimSpace(key) == "" {
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "当前线路没有可用的 API Key", 409))
		return
	}
	if baseURL != "demo" {
		if err := h.urls.ValidateFormalURL(ctx, baseURL); err != nil {
			response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "请输入可访问的公网 HTTPS 接口地址", 400))
			return
		}
	}
	if category == tp.CategoryProtocolProbe {
		if probes := tp.Probes(config.Protocols); len(probes) > 0 {
			params["probes"] = probes
		}
	}
	// Keep saved-line retests distinct from tests for unsaved drafts and other lines.
	fingerprint := h.fingerprint(input.ResourceID, input.ActorID+":line:"+input.LineID, accessLineInput{
		Model: config.Model, BaseURL: baseURL, APIKey: key, Protocols: config.Protocols,
	})
	result, err := h.starter.Start(ctx, tp.CreateCommand{
		ResourceID: input.ResourceID, ActorID: input.ActorID, Category: category, Owner: resource.SupplierName,
		Target: tp.Target{Model: config.Model, BaseURL: baseURL, APIKey: key}, Params: params,
		AccessLineID: config.LineID, ExpectedAccessLineRevision: config.Revision, TargetFingerprint: fingerprint, Source: tp.SourceAccessLineDraft,
		IdempotencyKey: strings.TrimSpace(c.GetHeader("Idempotency-Key")),
	})
	if err != nil {
		writeTestStartError(c, err)
		return
	}
	response.Success(c, gin.H{"job_id": result.LocalJobID})
}

func (h *resourceAccessLineHandler) openLineKey(resourceID, sealed string) (string, error) {
	if h.sealer == nil {
		return "", supply.ErrDependencyUnavailable
	}
	encoded, ok := strings.CutPrefix(sealed, "v1:")
	if !ok {
		return "", supply.ErrReadContract
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", supply.ErrReadContract
	}
	plain, err := h.sealer.Open(nil, nil, data, []byte(resourceID))
	if err != nil {
		return "", supply.ErrReadContract
	}
	return string(plain), nil
}

func (h *resourceAccessLineHandler) copyField(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	input, err := accessLineChangeIDs(c)
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	var req struct {
		accessLineRevision
		Field string `json:"field"`
	}
	if err := decodeSupplyRequestLimit(c, &req, []string{"expected_revision", "field"}, 4096); err != nil {
		supplyHTTPError(c, err)
		return
	}
	if _, err := planPositiveID(req.ExpectedRevision); err != nil {
		supplyHTTPError(c, err)
		return
	}
	switch req.Field {
	case "supplier_model_id", "base_url", "api_key":
	default:
		supplyHTTPError(c, supplyRequestError("field", "unknown access-line field"))
		return
	}
	input.ExpectedRevision = req.ExpectedRevision
	value, err := h.store.CopyField(c.Request.Context(), input, req.Field, h.openLineKey)
	if errors.Is(err, supply.ErrForbidden) {
		response.Error(c, apperr.New(apperr.ErrForbidden.Code, "没有权限复制该线路的当前配置，或凭据来源已失效", 403))
		return
	}
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	response.Success(c, gin.H{"value": value})
}

type accessLineUpdateRequest struct {
	accessLineRevision
	Name       string `json:"name"`
	Connection *struct {
		Model     string        `json:"supplier_model_id"`
		BaseURL   string        `json:"base_url"`
		APIKey    string        `json:"api_key"`
		Protocols []tp.Protocol `json:"protocols"`
	} `json:"connection"`
}

func accessLineChangeIDs(c *gin.Context) (supplypg.ResourceAccessLineChange, error) {
	resourceID, actorID, err := accessLineIDs(c)
	input := supplypg.ResourceAccessLineChange{ResourceID: resourceID, ActorID: actorID, LineID: c.Param("lineId")}
	if err == nil {
		_, err = planPositiveID(input.LineID)
	}
	return input, err
}

func (h *resourceAccessLineHandler) update(c *gin.Context) {
	input, err := accessLineChangeIDs(c)
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	var req accessLineUpdateRequest
	if err := decodeSupplyRequestLimit(c, &req, []string{"expected_revision", "name"}, 32768); err != nil {
		supplyHTTPError(c, err)
		return
	}
	input.Name = strings.TrimSpace(req.Name)
	if !validAccessLineField(input.Name, 128) {
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "接入信息名称未填写或格式不正确", 400))
		return
	}
	if next := req.Connection; next != nil {
		config := accessLineInput{Name: input.Name, Model: next.Model, BaseURL: next.BaseURL, APIKey: next.APIKey, Protocols: next.Protocols}
		if message := h.validate(c, &config, false); message != "" {
			response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, message, 400))
			return
		}
		parsed, err := url.ParseRequestURI(config.BaseURL)
		if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil ||
			parsed.Fragment != "" || parsed.RawQuery != "" {
			response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "请输入公网 HTTPS 接口地址", 400))
			return
		}
		input.Connection = &supplypg.ResourceAccessConnection{Model: config.Model, BaseURL: config.BaseURL, Protocols: config.Protocols}
		if config.APIKey != "" {
			if h.sealer == nil {
				supplyHTTPError(c, supply.ErrDependencyUnavailable)
				return
			}
			input.Connection.SealedKey = h.sealKey(input.ResourceID, config.APIKey)
		}
	}
	h.change(c, input, req.ExpectedRevision)
}

func (h *resourceAccessLineHandler) remove(c *gin.Context) {
	input, err := accessLineChangeIDs(c)
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	var req accessLineRevision
	if err := decodeSupplyRequestLimit(c, &req, []string{"expected_revision"}, 4096); err != nil {
		supplyHTTPError(c, err)
		return
	}
	input.Delete = true
	h.change(c, input, req.ExpectedRevision)
}

func (h *resourceAccessLineHandler) change(c *gin.Context, input supplypg.ResourceAccessLineChange, revision string) {
	if _, err := planPositiveID(revision); err != nil {
		supplyHTTPError(c, err)
		return
	}
	input.ExpectedRevision = revision
	err := h.store.Change(c.Request.Context(), input)
	switch {
	case errors.Is(err, supplypg.ErrFormalAccessLine):
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "已登记供货的线路只能改名", 409))
	case errors.Is(err, supply.ErrRevisionConflict):
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "线路或资源状态已变化，请刷新后重试", 409))
	case err != nil:
		supplyHTTPError(c, err)
	default:
		response.Success(c, gin.H{"id": input.LineID})
	}
}

func (h *resourceAccessLineHandler) setSupply(c *gin.Context) {
	identity, err := accessLineChangeIDs(c)
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	var req struct {
		ExpectedRevision  string `json:"expected_revision"`
		Enable            *bool  `json:"enable"`
		ExternalConfirmed bool   `json:"external_confirmed"`
		RiskAcknowledged  bool   `json:"risk_acknowledged"`
	}
	if err := decodeSupplyRequestLimit(c, &req, []string{"expected_revision", "enable", "external_confirmed"}, 4096); err != nil {
		supplyHTTPError(c, err)
		return
	}
	if _, err := planPositiveID(req.ExpectedRevision); err != nil {
		supplyHTTPError(c, err)
		return
	}
	if req.Enable == nil || !req.ExternalConfirmed {
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "请确认已在生产平台完成对应操作", 400))
		return
	}
	reason := "停用正式供货"
	if *req.Enable {
		reason = "设为正式供货"
	}
	meta, err := supplyWriteMeta(c, reason)
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	err = h.store.SetSupply(c.Request.Context(), meta, supplypg.ResourceAccessLineSupplyChange{
		ResourceID: identity.ResourceID, LineID: identity.LineID, ExpectedRevision: req.ExpectedRevision,
		Enable: *req.Enable, RiskAcknowledged: req.RiskAcknowledged, CanOpenSavedKey: h.sealer != nil,
	})
	switch {
	case errors.Is(err, supplypg.ErrLastSupplyLine):
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "已接入资源至少保留一条供货线路，请先启用另一条线路", 409))
	case errors.Is(err, supplypg.ErrSupplyLineRiskConfirmation):
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "连通性结果需要重新核对，请刷新线路后确认风险", 409))
	case errors.Is(err, supplypg.ErrSupplyLineConfig):
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "请先保存生产接口地址和可用的 API Key", 409))
	case err != nil:
		supplyHTTPError(c, err)
	default:
		receipt := gin.H{"id": identity.LineID, "formal_registered": *req.Enable}
		middleware.SetIdempotencyResult(c, receipt)
		response.Success(c, receipt)
	}
}
