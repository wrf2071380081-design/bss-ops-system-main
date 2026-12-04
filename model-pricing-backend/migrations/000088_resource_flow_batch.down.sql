-- 回滚 000088：恢复唯一约束，去掉批次锚点。
-- 注意：若已存在同供应商同模型的多个资源，恢复唯一索引会失败，
-- 需要先人工清理重复资源再执行本迁移。

DROP INDEX IF EXISTS idx_resource_flow;
DROP INDEX IF EXISTS idx_resource_supplier_model_region;

ALTER TABLE resource
  ADD CONSTRAINT uk_resource_supplier_model_region
  UNIQUE (supplier_id, standard_model_id, region);

ALTER TABLE resource DROP COLUMN IF EXISTS flow_id;
