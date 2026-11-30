-- 000084：商务主体属性（R5/R6/R24）+ 报价/申报快照补充币种与税率。
--
-- 口径（产品 v0.2.3，2026-11-30 与开发确认后的落法）：
--   1. 新增 subject_attribute（DOMESTIC 国内主体 / OVERSEAS 海外主体）作为**权威字段**。
--   2. 不新增 settle_currency 列：库里 000028 / 000037 已经有 settlement_currency，
--      再加一列会出现两个同义币种列、必然漂移。结算币种统一由 subject_attribute 派生：
--        DOMESTIC → CNY，OVERSEAS → USD
--      settlement_currency 自本迁移起**只作为派生结果的存储位**，不再接受独立编辑。
--   3. 历史数据不回填（000083 的教训：supplier 主行一被回填，
--      operation_log 里缺该键的旧快照就与主行不等，verifySupplierAuditSnapshot 会判
--      audit_status=INCOMPLETE、revision 归 0，整条供应商档案变只读）。
--      读取侧用 COALESCE(subject_attribute, region 映射) 兜底，两者都空才显示「待核对」。
--   4. region 自本迁移起**弃用（DEPRECATED）**：仅保留为历史区域标记，
--      新逻辑不得再用它做业务判定（不改 SUPPLIER_REGION_MISMATCH，那是既有业务规则）。
--
-- 只加可空列 + CHECK，不加 NOT NULL、不给默认值、不动任何既有数据。
ALTER TABLE supplier
  ADD COLUMN IF NOT EXISTS subject_attribute varchar(16) NULL;

ALTER TABLE supplier
  DROP CONSTRAINT IF EXISTS ck_supplier_subject_attribute;
ALTER TABLE supplier
  ADD CONSTRAINT ck_supplier_subject_attribute
  CHECK (subject_attribute IS NULL OR subject_attribute IN ('DOMESTIC', 'OVERSEAS'));

ALTER TABLE customer_profile
  ADD COLUMN IF NOT EXISTS subject_attribute varchar(16) NULL;

ALTER TABLE customer_profile
  DROP CONSTRAINT IF EXISTS ck_customer_subject_attribute;
ALTER TABLE customer_profile
  ADD CONSTRAINT ck_customer_subject_attribute
  CHECK (subject_attribute IS NULL OR subject_attribute IN ('DOMESTIC', 'OVERSEAS'));

COMMENT ON COLUMN supplier.subject_attribute         IS '商务主体属性：DOMESTIC 国内 / OVERSEAS 海外；NULL=历史未登记（读取回退到 region，仍为空则显示「待核对」）';
COMMENT ON COLUMN supplier.settlement_currency       IS '结算币种，由 subject_attribute 派生：DOMESTIC→CNY、OVERSEAS→USD；不再接受独立编辑';
COMMENT ON COLUMN supplier.region                    IS 'DEPRECATED（000084 起）：历史区域标记，仅供旧逻辑/展示回退，新逻辑以 subject_attribute 为准';
COMMENT ON COLUMN customer_profile.subject_attribute IS '商务主体属性：DOMESTIC 国内 / OVERSEAS 海外；NULL=历史未登记（读取回退到 region，仍为空则显示「待核对」）';
COMMENT ON COLUMN customer_profile.settlement_currency IS '结算币种，由 subject_attribute 派生：DOMESTIC→CNY、OVERSEAS→USD；不再接受独立编辑';
COMMENT ON COLUMN customer_profile.region            IS 'DEPRECATED（000084 起）：历史区域标记，仅供旧逻辑/展示回退，新逻辑以 subject_attribute 为准';

-- 报价 / 申报的快照：创建时记下主体币种、模型计价币种、税率三个值。
-- 只写快照，不参与任何金额计算（金额口径改动属后续任务）。
-- 历史单据保持 NULL —— 当时没有这三个口径，不补造。
ALTER TABLE customer_quote
  ADD COLUMN IF NOT EXISTS snapshot jsonb NULL;

ALTER TABLE submission
  ADD COLUMN IF NOT EXISTS snapshot jsonb NULL;

COMMENT ON COLUMN customer_quote.snapshot IS '报价创建时的商务口径快照：subject_currency / model_currency / tax_rate（只读留痕，不参与计算）';
COMMENT ON COLUMN submission.snapshot     IS '申报创建时的商务口径快照：subject_currency / model_currency / tax_rate（只读留痕，不参与计算）';
