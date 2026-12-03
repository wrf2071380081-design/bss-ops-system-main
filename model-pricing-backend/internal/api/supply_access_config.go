package api

import (
	"context"
	"errors"

	"github.com/gin-gonic/gin"
	"model_bss/internal/domain/supply"
	"model_bss/pkg/apperr"
	"model_bss/pkg/response"
)

// SupplyAccessConfigReader 读取「供应商申报配置」的只读视图。
//
// 依据 12-page §121：内部详情只展示供方准入来源，不授予修改或代供应商发起的权限。
type SupplyAccessConfigReader interface {
	Supplier(ctx context.Context, actorID, resourceID string) (*supply.SupplierAccessConfig, error)
	// AccessKey 返回准入 Key 明文，仅该资源的技术办理人可取（规则 14）。
	AccessKey(ctx context.Context, actorID, resourceID string) (string, error)
}

type supplyAccessConfigHandler struct{ reader SupplyAccessConfigReader }

type accessProtocolDTO struct {
	ID   string `json:"id"`
	Path string `json:"path"`
}

type supplierAccessConfigDTO struct {
	InterfaceModelID string              `json:"interface_model_id"`
	BaseURL          string              `json:"base_url"`
	KeySet           bool                `json:"key_set"`
	Protocols        []accessProtocolDTO `json:"protocols"`
}

// accessKey 返回供方准入 Key 明文。
//
// 只有该资源的技术办理人可调用；Key 不进入任何列表/详情响应，也不写日志。
// GET /api/internal/resources/:id/access-key
func (h *supplyAccessConfigHandler) accessKey(c *gin.Context) {
	if h == nil || h.reader == nil {
		supplyHTTPError(c, supply.ErrDependencyUnavailable)
		return
	}
	resourceID := c.Param("id")
	if _, err := planPositiveID(resourceID); err != nil {
		supplyHTTPError(c, err)
		return
	}
	actorID, err := reportActorID(c)
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	key, err := h.reader.AccessKey(c.Request.Context(), actorID, resourceID)
	if err != nil {
		switch {
		case errors.Is(err, supply.ErrForbidden):
			response.Error(c, apperr.New(apperr.ErrForbidden.Code, "只有该资源的技术办理人可以复制准入 Key", 403))
		case errors.Is(err, supply.ErrNotFound):
			response.Error(c, apperr.New(apperr.ErrNotFound.Code, "该资源还没有可复制的准入 Key", 404))
		default:
			supplyHTTPError(c, err)
		}
		return
	}
	response.Success(c, gin.H{"api_key": key})
}

// get 返回资源对应的供方准入来源。
//
// GET /api/internal/resources/:id/access-config
func (h *supplyAccessConfigHandler) get(c *gin.Context) {
	if h == nil || h.reader == nil {
		supplyHTTPError(c, supply.ErrDependencyUnavailable)
		return
	}
	resourceID := c.Param("id")
	if _, err := planPositiveID(resourceID); err != nil {
		supplyHTTPError(c, err)
		return
	}
	actorID, err := reportActorID(c)
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	cfg, err := h.reader.Supplier(c.Request.Context(), actorID, resourceID)
	if err != nil {
		supplyHTTPError(c, err)
		return
	}
	protocols := make([]accessProtocolDTO, 0, len(cfg.Protocols))
	for _, item := range cfg.Protocols {
		protocols = append(protocols, accessProtocolDTO{ID: item.ID, Path: item.Path})
	}
	response.Success(c, supplierAccessConfigDTO{
		InterfaceModelID: cfg.InterfaceModelID,
		BaseURL:          cfg.BaseURL,
		KeySet:           cfg.KeySet,
		Protocols:        protocols,
	})
}
