// Package api 的 supplier_test_config_group.go：供应商准入测试**配置组**接口（000052）。
//
// 为什么要有这层：000046 把测试 URL/Key 收成「主体级一条」，而原型申报页是**多组**——
// 卡片式列出若干配置组（每套一条 URL/Key），模型表格里每行挂一组，提交门槛按组校验。
// 本文件只做 HTTP 边界：参数校验、越权防护（supplier_id 只从登录态取）、错误码翻译。
//
// 三条纪律：
//  1. **永不回显 Key**：DTO 只有 has_api_key；
//  2. 停用只改 enabled，不物理删除（历史上挂在该组上的行与报告要能继续读）；
//  3. 修改某一组只刷新**挂在该组上**的未提交行快照（多组最核心的价值：
//     改 A 组不该让 B 组的测试结果失效）。
package api

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"model_bss/internal/api/middleware"
	tpdomain "model_bss/internal/domain/testplatform"
	"model_bss/internal/infra/supplypg"
	"model_bss/pkg/apperr"
	"model_bss/pkg/response"
)

// 与迁移 000052 的列宽一致。
const (
	testConfigGroupNameMaxLen = 64
	testConfigGroupURLMaxLen  = 512
)

var (
	errTestConfigGroupNameRequired = apperr.New(apperr.ErrInvalidParams.Code, "请填写配置组名称", 400)
	errTestConfigGroupNameTooLong  = apperr.New(apperr.ErrInvalidParams.Code, "配置组名称不能超过 64 个字符", 400)
	errTestConfigGroupURLRequired  = apperr.New(apperr.ErrInvalidParams.Code, "请填写测试接口 URL", 400)
	errTestConfigGroupURLInvalid   = apperr.New(apperr.ErrInvalidParams.Code, "测试接口 URL 必须是 http/https 地址", 400)
	errTestConfigGroupURLTooLong   = apperr.New(apperr.ErrInvalidParams.Code, "测试接口 URL 超出长度上限", 400)
	errTestConfigGroupKeyTooLong   = apperr.New(apperr.ErrInvalidParams.Code, "测试 API Key 超出长度上限", 400)
)

// TestConfigGroupDTO 是对外的配置组（**不含 Key**）。
type TestConfigGroupDTO struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	BaseURL   string `json:"base_url"`
	HasAPIKey bool   `json:"has_api_key"`
	Enabled   bool   `json:"enabled"`
	SortOrder int    `json:"sort_order"`
	UpdatedAt string `json:"updated_at,omitempty"`
	// Protocols 是该组选中的接口协议（000087）。**空数组 = 未选择**，
	// 发单时不传 probes、走平台默认；不要把它当成"全选"。
	Protocols []TestConfigProtocolDTO `json:"protocols"`
}

// TestConfigProtocolDTO 是配置组上的一条协议选择。
//
// 只回 id 与 path：name/kind 由「协议目录」接口提供，这里再回一遍就会出现
// 两份可能不一致的展示文案。path 为空表示"用平台目录里的默认路径"。
type TestConfigProtocolDTO struct {
	ID   string `json:"id"`
	Path string `json:"path,omitempty"`
}

func buildTestConfigProtocolDTOs(items []tpdomain.Protocol) []TestConfigProtocolDTO {
	out := make([]TestConfigProtocolDTO, 0, len(items))
	for _, item := range items {
		out = append(out, TestConfigProtocolDTO{ID: item.ID, Path: item.Path})
	}
	return out
}

func buildTestConfigGroupDTO(group supplypg.TestConfigGroup) TestConfigGroupDTO {
	dto := TestConfigGroupDTO{
		ID:        strconv.FormatInt(group.ID, 10),
		Name:      group.Name,
		BaseURL:   group.BaseURL,
		HasAPIKey: group.HasAPIKey,
		Enabled:   group.Enabled,
		SortOrder: group.SortOrder,
		Protocols: buildTestConfigProtocolDTOs(group.Protocols),
	}
	if !group.UpdatedAt.IsZero() {
		dto.UpdatedAt = group.UpdatedAt.Format(time.RFC3339)
	}
	return dto
}

// ProtocolCatalogPort 是「接口协议目录」端口（运行时从平台拉取，平台不可达时降级）。
//
// 定义在 api 侧而不是直接依赖 infra：路由装配只需要"能给出一份目录 + 是否降级"，
// 不需要知道它是缓存、是 HTTP、还是内置常量。
type ProtocolCatalogPort interface {
	List(ctx context.Context) (items []tpdomain.Protocol, stale bool)
}

// SupplierTestConfigGroupService 配置组的读写服务。
type SupplierTestConfigGroupService struct {
	store   *supplypg.TestConfigGroupStore
	catalog ProtocolCatalogPort
}

// NewSupplierTestConfigGroupService 构造。
//
// catalog 用于校验"这个协议 id 平台到底认不认"。为 nil 时退回内置 12 项
// （配置组仍可读写，只是没法跟上平台后续新增的协议）。
func NewSupplierTestConfigGroupService(store *supplypg.TestConfigGroupStore, catalog ProtocolCatalogPort) *SupplierTestConfigGroupService {
	if store == nil {
		return nil
	}
	return &SupplierTestConfigGroupService{store: store, catalog: catalog}
}

// protocolCatalog 取当前可用目录；catalog 未注入时退回内置清单。
func (s *SupplierTestConfigGroupService) protocolCatalog(ctx context.Context) (items []tpdomain.Protocol, stale bool) {
	if s.catalog == nil {
		return tpdomain.BuiltinProtocols(), true
	}
	return s.catalog.List(ctx)
}

// normalizeProtocols 校验并归一化一组的协议选择。
//
// 校验放在**服务层**而不是 handler：Create 与 Update 两条路都要过，
// 放 handler 里迟早有一条漏掉（改协议不校验 = 存进一个平台不认的 id，
// 到发单时才 400，现场离原因很远）。
func (s *SupplierTestConfigGroupService) normalizeProtocols(ctx context.Context, items []tpdomain.Protocol) ([]tpdomain.Protocol, error) {
	catalog, _ := s.protocolCatalog(ctx)
	if err := tpdomain.ValidateProtocols(items, catalog); err != nil {
		return nil, apperr.New(apperr.ErrInvalidParams.Code, err.Error(), 400)
	}
	return tpdomain.NormalizeProtocols(items), nil
}

// List 列出主体的全部组（含停用，前端要能展示并重新启用）。
func (s *SupplierTestConfigGroupService) List(ctx context.Context, supplierID int64) ([]TestConfigGroupDTO, error) {
	groups, err := s.store.List(ctx, supplierID)
	if err != nil {
		return nil, err
	}
	out := make([]TestConfigGroupDTO, 0, len(groups))
	for _, group := range groups {
		out = append(out, buildTestConfigGroupDTO(group))
	}
	return out, nil
}

// Create 新建一组。名称重复 → 409。
func (s *SupplierTestConfigGroupService) Create(ctx context.Context, supplierID int64, name, baseURL string, apiKey *string, protocols []tpdomain.Protocol, updatedBy int64) (*TestConfigGroupDTO, error) {
	trimmedName, trimmedURL, err := validateGroupInput(name, baseURL, apiKey)
	if err != nil {
		return nil, err
	}
	// 新建时没勾协议是合法的（= 走平台默认），与存量配置组行为一致。
	items, err := s.normalizeProtocols(ctx, protocols)
	if err != nil {
		return nil, err
	}
	group, err := s.store.Create(ctx, supplierID, trimmedName, trimmedURL, apiKey, items, updatedBy)
	if err != nil {
		return nil, err
	}
	dto := buildTestConfigGroupDTO(*group)
	return &dto, nil
}

// Update 局部更新：name / base_url / api_key / enabled **传哪个改哪个**。
//
// 这是真正的 PATCH 语义（000052 契约）：只传 base_url 时不能因为"没传 name"就 400，
// 否则前端将来只改 Key（最常见操作）会直接撞墙。四个字段都不传 = 空操作，
// 原样返回当前组（不报错、不写库）。
//
// 改完只在 URL/Key 变化时刷新**该组**上的未提交行（改名不改指纹，不需要刷）。
func (s *SupplierTestConfigGroupService) Update(ctx context.Context, supplierID, id int64, patch supplypg.TestConfigGroupPatch, updatedBy int64) (*TestConfigGroupDTO, error) {
	if err := validateTestConfigGroupPatch(&patch); err != nil {
		return nil, err
	}
	if patch.Name == nil && patch.BaseURL == nil && patch.APIKey == nil && patch.Enabled == nil && patch.Protocols == nil {
		// 空操作：读当前状态返回，不写库。
		current, err := s.store.GetForTest(ctx, supplierID, id)
		if err != nil {
			return nil, err
		}
		dto := buildTestConfigGroupDTO(current.TestConfigGroup)
		return &dto, nil
	}
	// 协议同样要过校验（非法 id / 重复 / path 形态 / 上限），并归一化成
	// 「按 id 升序」再入库——顺序影响指纹，不归一化会让「只是调了勾选顺序」
	// 也判成目标变更，旧证据白失效一次。
	if patch.Protocols != nil {
		items, itemsErr := s.normalizeProtocols(ctx, *patch.Protocols)
		if itemsErr != nil {
			return nil, itemsErr
		}
		patch.Protocols = &items
	}
	group, err := s.store.Update(ctx, supplierID, id, patch, updatedBy)
	if err != nil {
		return nil, err
	}
	// 协议变化同样是「受测配置变更」：刷该组上未提交行的快照与指纹，
	// 页面上这些行才会显示「目标已变更，需重测」。不新造失效机制，沿用 URL/Key 那套。
	if patch.BaseURL != nil || patch.APIKey != nil || patch.Protocols != nil {
		if err := s.store.RefreshOpenRowSnapshotsByGroup(ctx, supplierID, id); err != nil {
			return nil, err
		}
	}
	dto := buildTestConfigGroupDTO(*group)
	return &dto, nil
}

// validateTestConfigGroupPatch 只校验**传了的**字段，并顺手把值 trim 干净。
//
// 与 Create 的差别：Create 必须同时有 name 与 base_url，PATCH 只要校验出现的那几个。
func validateTestConfigGroupPatch(patch *supplypg.TestConfigGroupPatch) error {
	if patch == nil {
		return nil
	}
	if patch.Name != nil {
		name := strings.TrimSpace(*patch.Name)
		if name == "" {
			return errTestConfigGroupNameRequired
		}
		if len([]rune(name)) > testConfigGroupNameMaxLen {
			return errTestConfigGroupNameTooLong
		}
		patch.Name = &name
	}
	if patch.BaseURL != nil {
		baseURL := strings.TrimSpace(*patch.BaseURL)
		if baseURL == "" {
			return errTestConfigGroupURLRequired
		}
		if len(baseURL) > testConfigGroupURLMaxLen {
			return errTestConfigGroupURLTooLong
		}
		if !validTestBaseURL(baseURL) {
			return errTestConfigGroupURLInvalid
		}
		patch.BaseURL = &baseURL
	}
	if patch.APIKey != nil {
		key := strings.TrimSpace(*patch.APIKey)
		if len(key) > credentialKeyMaxLen {
			return errTestConfigGroupKeyTooLong
		}
		patch.APIKey = &key
	}
	return nil
}

// Disable 停用一组（不删）。
//
// 不拦「停用最后一个组」：停用是配置动作，「先停旧组再建新组」是正常操作序列；
// 兜底在提交门槛（没有可用组就提交不了）。
func (s *SupplierTestConfigGroupService) Disable(ctx context.Context, supplierID, id int64, updatedBy int64) (*TestConfigGroupDTO, error) {
	group, err := s.store.Disable(ctx, supplierID, id, updatedBy)
	if err != nil {
		return nil, err
	}
	dto := buildTestConfigGroupDTO(*group)
	return &dto, nil
}

// validateGroupInput 只校验**传了**的字段（Update 是局部更新）。
func validateGroupInput(name, baseURL string, apiKey *string) (string, string, error) {
	trimmedName := strings.TrimSpace(name)
	if trimmedName == "" {
		return "", "", errTestConfigGroupNameRequired
	}
	if len([]rune(trimmedName)) > testConfigGroupNameMaxLen {
		return "", "", errTestConfigGroupNameTooLong
	}
	trimmedURL := strings.TrimSpace(baseURL)
	if trimmedURL == "" {
		return "", "", errTestConfigGroupURLRequired
	}
	if len(trimmedURL) > testConfigGroupURLMaxLen {
		return "", "", errTestConfigGroupURLTooLong
	}
	// 复用主体凭据的同一把尺子（含 `demo` 放行）。
	if !validTestBaseURL(trimmedURL) {
		return "", "", errTestConfigGroupURLInvalid
	}
	if apiKey != nil && len(strings.TrimSpace(*apiKey)) > credentialKeyMaxLen {
		return "", "", errTestConfigGroupKeyTooLong
	}
	return trimmedName, trimmedURL, nil
}

// protocolInput 是请求体里的一条协议选择。
//
// 与 DTO 分开定义：入参允许缺 path（= 用平台默认），出参也一样，
// 但入参没有 name/kind —— 那两个字段由平台目录决定，客户端传了也不采信。
type protocolInput struct {
	ID   string `json:"id"`
	Path string `json:"path"`
}

func protocolInputsToDomain(inputs []protocolInput) []tpdomain.Protocol {
	items := make([]tpdomain.Protocol, 0, len(inputs))
	for _, item := range inputs {
		items = append(items, tpdomain.Protocol{ID: item.ID, Path: item.Path})
	}
	return items
}

// writeTestConfigGroupError 把仓储错误翻译成可读的 HTTP 错误。
func writeTestConfigGroupError(c *gin.Context, err error) {
	var appErr apperr.Error
	switch {
	case errors.Is(err, supplypg.ErrTestConfigGroupNameTaken):
		response.Error(c, apperr.New(apperr.ErrConflict.Code, err.Error(), 409))
	case errors.Is(err, supplypg.ErrTestConfigGroupNotFound):
		response.Error(c, apperr.New(apperr.ErrNotFound.Code, err.Error(), 404))
	case errors.As(err, &appErr):
		response.Error(c, appErr)
	default:
		response.Error(c, apperr.ErrSystem)
	}
}

// ---- handler ----

// SupplierTestConfigGroupHandler 是配置组的 HTTP 入口。
type SupplierTestConfigGroupHandler struct {
	svc *SupplierTestConfigGroupService
}

// NewSupplierTestConfigGroupHandler 构造。
func NewSupplierTestConfigGroupHandler(svc *SupplierTestConfigGroupService) *SupplierTestConfigGroupHandler {
	return &SupplierTestConfigGroupHandler{svc: svc}
}

// list 列出本主体的配置组。
//
//	@Summary	供应商准入测试配置组（列表）
//	@Tags		供应商门户
//	@Produce	json
//	@Security	BearerAuth
//	@Success	200	{object}	api.APIResponse
//	@Router		/api/supplier/test-config-groups [get]
func (h *SupplierTestConfigGroupHandler) list(c *gin.Context) {
	supplierID, _, ok := supplierIDFromLogin(c)
	if !ok {
		return
	}
	list, err := h.svc.List(c.Request.Context(), supplierID)
	if err != nil {
		writeTestConfigGroupError(c, err)
		return
	}
	response.Success(c, gin.H{"list": list})
}

type createTestConfigGroupRequest struct {
	Name    string  `json:"name"`
	BaseURL string  `json:"base_url"`
	APIKey  *string `json:"api_key"`
	// Protocols 可缺省：不传 = 不选协议（走平台默认），与存量配置组一致。
	Protocols []protocolInput `json:"protocols"`
}

// create 新建一组。
//
//	@Summary	供应商准入测试配置组（新建）
//	@Tags		供应商门户
//	@Accept		json
//	@Produce	json
//	@Security	BearerAuth
//	@Success	200	{object}	api.APIResponse
//	@Router		/api/supplier/test-config-groups [post]
func (h *SupplierTestConfigGroupHandler) create(c *gin.Context) {
	supplierID, accountID, ok := supplierIDFromLogin(c)
	if !ok {
		return
	}
	var req createTestConfigGroupRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "请求体格式不正确", 400))
		return
	}
	dto, err := h.svc.Create(c.Request.Context(), supplierID, req.Name, req.BaseURL, req.APIKey,
		protocolInputsToDomain(req.Protocols), accountID)
	if err != nil {
		writeTestConfigGroupError(c, err)
		return
	}
	middleware.SetIdempotencyResult(c, dto)
	response.Success(c, dto)
}

type patchTestConfigGroupRequest struct {
	Name    *string `json:"name"`
	BaseURL *string `json:"base_url"`
	// api_key 三态：不传=不改；传 ""=清空；传值=覆盖。
	APIKey  *string `json:"api_key"`
	Enabled *bool   `json:"enabled"`
	// protocols 三态：不传=不改；传 [] = 清空（回到平台默认）；传值=覆盖。
	// 用指针区分「没这个键」和「传了个空数组」——后者是清空协议，语义完全不同。
	Protocols *[]protocolInput `json:"protocols"`
}

// update 局部更新一组（改名/换 URL/换 Key/启停）。
//
//	@Summary	供应商准入测试配置组（修改/启停）
//	@Tags		供应商门户
//	@Accept		json
//	@Produce	json
//	@Security	BearerAuth
//	@Router		/api/supplier/test-config-groups/{id} [patch]
func (h *SupplierTestConfigGroupHandler) update(c *gin.Context) {
	supplierID, accountID, ok := supplierIDFromLogin(c)
	if !ok {
		return
	}
	id, err := positiveID(c.Param("id"))
	if err != nil {
		response.Error(c, apperr.ErrInvalidParams)
		return
	}
	var req patchTestConfigGroupRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Error(c, apperr.New(apperr.ErrInvalidParams.Code, "请求体格式不正确", 400))
		return
	}
	// 空 body 是合法的空操作（PATCH 语义），不再 400。
	var protocols *[]tpdomain.Protocol
	if req.Protocols != nil {
		items := protocolInputsToDomain(*req.Protocols)
		protocols = &items
	}
	dto, err := h.svc.Update(c.Request.Context(), supplierID, id, supplypg.TestConfigGroupPatch{
		Name: req.Name, BaseURL: req.BaseURL, APIKey: req.APIKey, Enabled: req.Enabled,
		Protocols: protocols,
	}, accountID)
	if err != nil {
		writeTestConfigGroupError(c, err)
		return
	}
	middleware.SetIdempotencyResult(c, dto)
	response.Success(c, dto)
}

// disable 停用一组（不删除）。
//
//	@Summary	供应商准入测试配置组（停用）
//	@Tags		供应商门户
//	@Produce	json
//	@Security	BearerAuth
//	@Router		/api/supplier/test-config-groups/{id}/disable [post]
func (h *SupplierTestConfigGroupHandler) disable(c *gin.Context) {
	supplierID, accountID, ok := supplierIDFromLogin(c)
	if !ok {
		return
	}
	id, err := positiveID(c.Param("id"))
	if err != nil {
		response.Error(c, apperr.ErrInvalidParams)
		return
	}
	dto, err := h.svc.Disable(c.Request.Context(), supplierID, id, accountID)
	if err != nil {
		writeTestConfigGroupError(c, err)
		return
	}
	middleware.SetIdempotencyResult(c, dto)
	response.Success(c, dto)
}

// registerSupplierTestConfigGroupRoutes 挂载配置组路由。
//
// 鉴权与 /supplier/test-credential 一致：只走 AuthN（供应商门户零内部权限点），
// supplier_id 只从登录态解析；写接口挂幂等（红线 5）。
func registerSupplierTestConfigGroupRoutes(protected *gin.RouterGroup, deps Deps, idempotent gin.HandlerFunc) {
	if deps.SupplierTestConfigGroups == nil {
		return
	}
	handler := NewSupplierTestConfigGroupHandler(deps.SupplierTestConfigGroups)
	protected.GET("/test-config-groups", handler.list)
	protected.POST("/test-config-groups", idempotent, handler.create)
	protected.PATCH("/test-config-groups/:id", idempotent, handler.update)
	protected.POST("/test-config-groups/:id/disable", idempotent, handler.disable)
}
