-- 000090: 客户「首次业务区域」
--
-- 依据 12-page §110/§214：常规档案移除「首次登记区域」，账户设置也不展示它——
-- 它只保留为**历史事实**（客户第一次接触/落地在哪个区域），不作为当前主体属性。
-- 01 §43：「旧首次登记区域保留原事实，不作为当前主体固定属性或常规档案字段。」
--
-- 与商务主体属性（subject_attribute）语义不同：
--   首次业务区域 = 一次性录入的区域事实（国内/海外）
--   商务主体属性 = 当前商务身份，决定结算币种与税率，可变更
-- 两者允许不一致（国内区域接触、后续按海外主体结算）。
ALTER TABLE customer_profile ADD COLUMN IF NOT EXISTS first_region varchar(16);

-- 历史数据回填：无法还原真实来源时按当前主体属性补齐，避免空值。
UPDATE customer_profile SET first_region = region WHERE first_region IS NULL;
UPDATE customer_profile SET first_region = 'CN' WHERE first_region IS NULL;

ALTER TABLE customer_profile DROP CONSTRAINT IF EXISTS ck_customer_first_region;
ALTER TABLE customer_profile ADD CONSTRAINT ck_customer_first_region
  CHECK (first_region IN ('CN', 'OVERSEAS'));
