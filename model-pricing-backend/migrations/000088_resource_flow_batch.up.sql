-- 000088: 申报批次锚点 + 允许同供应商同模型多资源
--
-- 依据产品《供应商申报相关规则解释》：
--   §2「同一供应商可以对同一标准模型申报多个独立供货资源，即使接入平台、接口模型 ID、
--      Base URL、API Key、资源类型及采购价格完全相同，也允许合法新增」
--   §3「各获批批次独立分派技术办理人……允许多个批次并行办理，正式分派后不得改派或自动合并批次」
--
-- 原实现有两处与之冲突：
--   1) uk_resource_supplier_model_region(supplier_id, standard_model_id, region) 唯一，
--      第二次申报同模型直接 409；
--   2) 资源与准入流程之间没有锚点，只能靠「一个供应商一条 flow」间接定位，
--      一旦允许并行批次就无法回答「这个资源属于哪一批」。

-- 1) 资源挂到批次（准入流程）。历史资源回填到该供应商当前进行中的流程（没有则最近一条）。
ALTER TABLE resource ADD COLUMN IF NOT EXISTS flow_id bigint;

UPDATE resource r
SET flow_id = COALESCE(
  (SELECT f.id FROM onboarding_flow f
    WHERE f.kind = 'SUPPLIER' AND f.owner_id = r.supplier_id AND f.status = 'PROCESSING'
    ORDER BY f.id DESC LIMIT 1),
  (SELECT f.id FROM onboarding_flow f
    WHERE f.kind = 'SUPPLIER' AND f.owner_id = r.supplier_id
    ORDER BY f.id DESC LIMIT 1)
)
WHERE r.flow_id IS NULL;

-- 2) 唯一约束降级为普通索引：同模型多资源是合法业务，不再靠库拦。
-- 注意：它是以 UNIQUE INDEX 形式存在的（不是 constraint），DROP CONSTRAINT 删不掉。
DROP INDEX IF EXISTS uk_resource_supplier_model_region;
CREATE INDEX IF NOT EXISTS idx_resource_supplier_model_region
  ON resource (supplier_id, standard_model_id, region);

-- 3) 批次查询索引：按流程看资源列表 / 算批次进度。
CREATE INDEX IF NOT EXISTS idx_resource_flow ON resource (flow_id);
