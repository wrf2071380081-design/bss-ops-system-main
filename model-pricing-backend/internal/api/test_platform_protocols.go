// Package api 的 test_platform_protocols.go：**接口协议目录**（v2 任务 23）。
//
// 为什么要有这个接口：配置组的「接口协议」勾选项必须来自平台的 protocolprobe 目录，
// 不能在前后端各硬编码一份——平台加一条协议（比如新的视频接口），供应商得能选到；
// 我们这边写死，就只能等下一次发版。
//
// 两条纪律：
//  1. **运行时拉取**（带 10 分钟缓存），内置 12 项只作兜底；
//  2. 平台不可达时返回 200 + 内置清单 + stale=true，**绝不 500**——
//     这个接口挂了，供应商连配置组里的 URL/Key 都改不了（对话框靠它渲染）。
//
// 同一份数据挂两个门户：供应商侧自己用，内部侧给运营核对"供应商到底能选什么"。
package api

import (
	"context"

	"github.com/gin-gonic/gin"

	tpdomain "model_bss/internal/domain/testplatform"
	"model_bss/pkg/response"
)

// TestPlatformProtocolDTO 是协议目录里的一条。
type TestPlatformProtocolDTO struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	Path   string `json:"path"`
	Source string `json:"source"`
}

// TestPlatformProtocolsDTO 是目录响应。
//
// stale=true 表示这批数据是内置兜底（平台不可达），前端据此给一句轻提示，
// 但不拦人：供应商仍可以勾选、仍可以保存。
type TestPlatformProtocolsDTO struct {
	Items []TestPlatformProtocolDTO `json:"items"`
	Stale bool                      `json:"stale"`
}

// TestPlatformProtocolHandler 是协议目录的 HTTP 入口。
type TestPlatformProtocolHandler struct {
	catalog ProtocolCatalogPort
}

// NewTestPlatformProtocolHandler 构造；catalog 为 nil 时返回内置清单。
func NewTestPlatformProtocolHandler(catalog ProtocolCatalogPort) *TestPlatformProtocolHandler {
	return &TestPlatformProtocolHandler{catalog: catalog}
}

// protocolCatalog 取目录（nil 安全）。
func (h *TestPlatformProtocolHandler) protocolCatalog(ctx context.Context) ([]tpdomain.Protocol, bool) {
	if h == nil || h.catalog == nil {
		return tpdomain.BuiltinProtocols(), true
	}
	return h.catalog.List(ctx)
}

// buildProtocolsDTO 把领域协议翻成响应体。空列表返回 []（不是 null），前端不用判空。
func buildProtocolsDTO(items []tpdomain.Protocol, stale bool) TestPlatformProtocolsDTO {
	list := make([]TestPlatformProtocolDTO, 0, len(items))
	for _, item := range items {
		source := item.Source
		if source == "" {
			source = tpdomain.ProtocolSourceBuiltin
		}
		list = append(list, TestPlatformProtocolDTO{
			ID: item.ID, Name: item.Name, Kind: item.Kind, Path: item.Path, Source: source,
		})
	}
	return TestPlatformProtocolsDTO{Items: list, Stale: stale}
}

// list 供应商门户：协议目录。
//
//	@Summary	供应商准入测试（接口协议目录）
//	@Tags		供应商门户
//	@Produce	json
//	@Security	BearerAuth
//	@Success	200	{object}	api.APIResponse
//	@Router		/api/supplier/test-config-groups/protocols [get]
func (h *TestPlatformProtocolHandler) listSupplier(c *gin.Context) {
	items, stale := h.protocolCatalog(c.Request.Context())
	response.Success(c, buildProtocolsDTO(items, stale))
}

// listInternal 内部门户：协议目录（运营核对用，与供应商侧同一份数据）。
//
//	@Summary	测试平台（接口协议目录）
//	@Tags		内部·模型与供应
//	@Produce	json
//	@Security	BearerAuth
//	@Success	200	{object}	api.APIResponse
//	@Router		/api/internal/test-platform/protocols [get]
func (h *TestPlatformProtocolHandler) listInternal(c *gin.Context) {
	items, stale := h.protocolCatalog(c.Request.Context())
	response.Success(c, buildProtocolsDTO(items, stale))
}
