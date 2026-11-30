-- 000086 down：比率 → 百分数（v2 任务 03）。
--
-- 顺序不能反：先 DROP 掉 ck_supplier_tax_rate，再 ×100。
-- 否则 0.0600 × 100 = 6.00 会立刻违反 CHECK(tax_rate <= 1)，down 直接失败。
--
-- 可逆性说明：本批比率固定 4 位小数，×100 恰好是 2 位百分数（0.0625 → 6.25），
-- 因此是**无损**的。若将来比率放开到 4 位以上，这里就会变成有损转换（会被
-- numeric(6,2) 静默四舍五入），届时必须另写数据迁移而不是简单的 *100。

ALTER TABLE supplier DROP CONSTRAINT IF EXISTS ck_supplier_tax_rate;

ALTER TABLE supplier
  ALTER COLUMN tax_rate TYPE numeric(6, 2) USING (tax_rate * 100);

COMMENT ON COLUMN supplier.tax_rate IS
  '税率（百分数口径，6.00 = 6%）。NULL=未填写。注意：v2 任务 03 前的历史口径，仅 down 回滚后成立。';
