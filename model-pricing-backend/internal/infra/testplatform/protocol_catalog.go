package testplatform

import (
	"context"
	"net/http"

	tpdomain "model_bss/internal/domain/testplatform"
)

// protocolCatalogPath 是平台的协议目录接口（任务 23 §1.1 实测确认）。
//
// 完整地址：{base_url}/api/v1/protocolprobe/protocols，base_url 形如
// http://10.19.218.33:18080/open-api —— endpoint() 负责补 /api/v1。
const protocolCatalogPath = "/protocolprobe/protocols"

// protocolCatalogPayload 是目录响应体。
//
// 只解析我们真正要用的四个字段：平台未来多给字段不该让这里失败。
type protocolCatalogPayload struct {
	Items []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		Kind string `json:"kind"`
		Path string `json:"path"`
	} `json:"items"`
}

// Protocols 拉取平台协议目录。
//
// 平台契约（实测，别改）：data.items 是对象数组，每项有 id/name/kind/path。
// 返回空列表由调用方按"不可用"处理（降级到内置清单），这里只负责"拿到了什么就返回什么"。
func (c *Client) Protocols(ctx context.Context) ([]tpdomain.Protocol, error) {
	var payload protocolCatalogPayload
	if err := c.do(ctx, http.MethodGet, protocolCatalogPath, nil, "", &payload); err != nil {
		return nil, err
	}
	out := make([]tpdomain.Protocol, 0, len(payload.Items))
	for _, item := range payload.Items {
		if item.ID == "" {
			continue
		}
		out = append(out, tpdomain.Protocol{
			ID: item.ID, Name: item.Name, Kind: item.Kind, Path: item.Path,
			Source: tpdomain.ProtocolSourcePlatform,
		})
	}
	return out, nil
}
