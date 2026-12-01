-- 000087 down：移除配置组自选接口协议。
--
-- 顺序：先删约束再删列（约束引用 protocols，DROP COLUMN 会连带删掉，但显式写更好读）。
--
-- 可逆性：protocols 的内容在 down 之后**不可恢复**。这是有意的——
-- 迁移前的语义就是「没有协议选择」，回滚即回到平台默认探测；
-- 若要保住供应商的选择，回滚前先导出该列。

ALTER TABLE supplier_test_config_group DROP CONSTRAINT IF EXISTS ck_stcg_protocols_is_array;

ALTER TABLE supplier_test_config_group DROP COLUMN IF EXISTS protocols;
