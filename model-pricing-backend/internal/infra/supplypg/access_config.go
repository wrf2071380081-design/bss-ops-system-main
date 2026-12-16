package supplypg

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"model_bss/internal/domain/supply"
)

// AccessConfigReader 读取「供应商申报配置」（只读）。
//
// 来源固定一条链路：resource → 最近的模型新增申报行。
// 不做多来源兜底：旧数据缺字段就显示「未记录」，避免把两套口径混在一起。
type AccessConfigReader struct {
	db     *sql.DB
	schema string
}

func NewAccessConfigReader(db *sql.DB, schema string) (*AccessConfigReader, error) {
	if db == nil || !modelSchemaName.MatchString(schema) {
		return nil, errors.New("access config reader: invalid database or schema")
	}
	return &AccessConfigReader{db: db, schema: schema}, nil
}

func (r *AccessConfigReader) table(name string) string { return r.schema + "." + name }

// Supplier 返回该资源的供方准入来源。资源不存在返回 ErrNotFound。
func (r *AccessConfigReader) Supplier(ctx context.Context, actorID, resourceID string) (*supply.SupplierAccessConfig, error) {
	if r == nil || r.db == nil {
		return nil, supply.ErrDependencyUnavailable
	}
	if !modelIdentity(actorID) || !modelIdentity(resourceID) {
		return nil, supply.ErrForbidden
	}
	const query = `
SELECT COALESCE(res.supplier_model_name, ''), COALESCE(sr.test_base_url, ''),
       (sr.test_api_key_enc IS NOT NULL AND BTRIM(sr.test_api_key_enc) <> ''),
       COALESCE(sr.protocols, '[]'::jsonb)
FROM %s res
LEFT JOIN LATERAL (
  SELECT sr.test_base_url,sr.test_api_key_enc,sr.protocols
  FROM %s sr JOIN %s h ON h.id=sr.submission_id AND h.kind='MODEL_NEW'
  WHERE sr.resource_id = res.id
  ORDER BY sr.id DESC
  LIMIT 1
) sr ON TRUE
WHERE res.id = $1`
	var out supply.SupplierAccessConfig
	var protocols []byte
	err := r.db.QueryRowContext(ctx, fmt.Sprintf(query,
		r.table("resource"), r.table("submission_row_with_config"), r.table("submission")),
		resourceID).Scan(&out.InterfaceModelID, &out.BaseURL, &out.KeySet, &protocols)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, supply.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read access config: %w", err)
	}
	out.Protocols = decodeAccessProtocols(protocols)
	return &out, nil
}

// decodeAccessProtocols 解析配置组的 protocols。
//
// 结构是平台/申报侧写入的 [{id,path}]；解析不出来时返回空列表，
// 「接口协议与路径」显示「未记录」——不猜、不兜底。
func decodeAccessProtocols(raw []byte) []supply.AccessProtocol {
	if len(raw) == 0 {
		return []supply.AccessProtocol{}
	}
	var items []struct {
		ID   string `json:"id"`
		Path string `json:"path"`
	}
	if err := json.Unmarshal(raw, &items); err != nil {
		return []supply.AccessProtocol{}
	}
	out := make([]supply.AccessProtocol, 0, len(items))
	for _, item := range items {
		if item.ID == "" && item.Path == "" {
			continue
		}
		out = append(out, supply.AccessProtocol{ID: item.ID, Path: item.Path})
	}
	return out
}

// AccessKey 返回供方准入 Key 明文，**仅该资源的技术办理人**可取。
//
// 依据规则 14 / 22 §64：指定技术办理人可直接复制来源明确的已保存申报 Key；
// 但 Key 明文不进入操作记录、测试报告、错误提示，所以只能通过这个专用接口一次性返回，
// 不进列表/详情响应。
//
// 「技术办理人」= 该供应商最新准入流程里 CONFIG 节点的 assignee
// （与原生办理流的节点口径一致，不用 Proof 判定——那会把技术办理人误判成无权）。
func (r *AccessConfigReader) AccessKey(ctx context.Context, actorID, resourceID string) (string, error) {
	if r == nil || r.db == nil {
		return "", supply.ErrDependencyUnavailable
	}
	if !modelIdentity(actorID) || !modelIdentity(resourceID) {
		return "", supply.ErrForbidden
	}
	const query = `
SELECT COALESCE(sr.test_api_key_enc, ''), COALESCE(n.assignee_id, 0)
FROM %s res
LEFT JOIN LATERAL (
  SELECT sr.test_api_key_enc FROM %s sr JOIN %s h ON h.id=sr.submission_id AND h.kind='MODEL_NEW'
  WHERE sr.resource_id = res.id ORDER BY sr.id DESC LIMIT 1
) sr ON TRUE
LEFT JOIN LATERAL (
  -- 按资源自己的批次取办理人（resource.flow_id，000088 起有锚点）。
  -- 原实现按「该供应商最近一条流程」推断：一个供应商只有一条流程时碰巧成立，
  -- 但产品规则允许各批次并行办理、独立分派（《供应商申报相关规则解释》§3），
  -- 一旦并行就会取到别的批次的办理人。
  SELECT nn.assignee_id
  FROM %s nn
  WHERE nn.flow_id = res.flow_id AND nn.node_key = 'CONFIG'
  ORDER BY nn.id DESC
  LIMIT 1
) n ON TRUE
WHERE res.id = $1`
	var apiKey string
	var assignee int64
	err := r.db.QueryRowContext(ctx, fmt.Sprintf(query,
		r.table("resource"), r.table("submission_row_with_config"), r.table("submission"),
		r.table("onboarding_node")), resourceID).Scan(&apiKey, &assignee)
	if errors.Is(err, sql.ErrNoRows) {
		return "", supply.ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("read access key: %w", err)
	}
	// 不是该资源的技术办理人：一律拒绝，且不区分「没有 Key」和「无权限」。
	var actor int64
	if _, err := fmt.Sscan(actorID, &actor); err != nil || actor != assignee {
		return "", supply.ErrForbidden
	}
	if apiKey == "" {
		return "", supply.ErrNotFound
	}
	return apiKey, nil
}
