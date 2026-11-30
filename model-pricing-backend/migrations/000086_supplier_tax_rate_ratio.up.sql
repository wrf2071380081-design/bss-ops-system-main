-- 000086：supplier.tax_rate 百分数 → 比率（v2 任务 03）。
--
-- 背景：同一个「税率」在两处用了不同单位——
--   supplier.tax_rate          numeric(6,2)  百分数  6.00
--   customer_profile.tax_rate  numeric(6,4)  比率    0.0600
-- 任务 01 写快照时也照搬了差异（申报快照 "6.00"、报价快照 "0.0600"），
-- 任何人拿快照做一次乘法就是 100 倍的错。本迁移只改 supplier 一侧。
--
-- 三件事必须同时成立：
--   1) 存量值除以 100（NULL 保持 NULL，不 COALESCE 成 0）；
--   2) 转换前后都断言值域，越界**直接失败**，不静默留脏数据；
--   3) 落一个**持久 CHECK 约束**：numeric(6,4) 的整数位留了两位，
--      6.0000 能静默写进去；迁移里的断言只在那一瞬间有效，挡不住之后
--      代码里漏删一处 ×100。持久约束才是防线。
--
-- down 迁移必须先 DROP 这个 CHECK 再 ×100，否则 0.0600→6.00 违反约束、down 直接失败。

-- ---------------------------------------------------------------
-- 1) 转换前断言：存量百分数必须落在 [0, 100]
-- ---------------------------------------------------------------
DO $$
DECLARE
  bad_count bigint;
  sample_id bigint;
BEGIN
  SELECT count(*) INTO bad_count FROM supplier WHERE tax_rate IS NOT NULL AND (tax_rate < 0 OR tax_rate > 100);
  IF bad_count > 0 THEN
    SELECT id INTO sample_id FROM supplier WHERE tax_rate IS NOT NULL AND (tax_rate < 0 OR tax_rate > 100) ORDER BY id LIMIT 1;
    RAISE EXCEPTION 'supplier.tax_rate 存在越界百分数：% 行（样例 id=%），期望 [0,100]，迁移终止', bad_count, sample_id;
  END IF;
END $$;

-- ---------------------------------------------------------------
-- 2) 百分数 → 比率（numeric(6,2) → numeric(6,4)）
--    USING 里的除法对 NULL 自动保持 NULL，不会被 COALESCE 成 0。
-- ---------------------------------------------------------------
ALTER TABLE supplier
  ALTER COLUMN tax_rate TYPE numeric(6, 4) USING (tax_rate / 100);

-- ---------------------------------------------------------------
-- 3) 转换后断言：必须落在 [0, 1]
-- ---------------------------------------------------------------
DO $$
DECLARE
  bad_count bigint;
  sample_id bigint;
  sample_value text;
BEGIN
  SELECT count(*) INTO bad_count FROM supplier WHERE tax_rate IS NOT NULL AND (tax_rate < 0 OR tax_rate > 1);
  IF bad_count > 0 THEN
    SELECT id, tax_rate::text INTO sample_id, sample_value
      FROM supplier WHERE tax_rate IS NOT NULL AND (tax_rate < 0 OR tax_rate > 1) ORDER BY id LIMIT 1;
    RAISE EXCEPTION '转换后 supplier.tax_rate 越界：% 行（样例 id=% 值=%），期望 [0,1]，迁移终止', bad_count, sample_id, sample_value;
  END IF;
END $$;

-- ---------------------------------------------------------------
-- 4) 持久约束：把「税率是比率」固化到库上
--    命名带表前缀，避免与 customer 侧将来可能加的约束撞名。
-- ---------------------------------------------------------------
ALTER TABLE supplier
  ADD CONSTRAINT ck_supplier_tax_rate
  CHECK (tax_rate IS NULL OR (tax_rate >= 0 AND tax_rate <= 1));

COMMENT ON COLUMN supplier.tax_rate IS
  '税率（比率口径，0.0600 = 6%）。NULL=未填写；由 ck_supplier_tax_rate 约束在 [0,1]。与 customer_profile.tax_rate 口径一致。';
