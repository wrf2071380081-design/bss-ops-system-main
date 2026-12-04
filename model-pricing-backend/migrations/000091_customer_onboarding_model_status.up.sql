-- 000091: 客户开通支持「部分开通」
--
-- 依据 15-ux §79「取消只针对未开通模型并留原因；部分开通仍有剩余，全取消与全成功分开」，
-- 06-state §127「部分开通仍待办；全取消不显示全成功」。
-- 之前 customer_onboarding_model 没有状态列，确认开通只能整批处理，
-- 无法表达「这批里先开一部分、其余取消」。

ALTER TABLE customer_onboarding_model ADD COLUMN IF NOT EXISTS status varchar(16) NOT NULL DEFAULT 'PENDING';
ALTER TABLE customer_onboarding_model ADD COLUMN IF NOT EXISTS cancel_reason text;

ALTER TABLE customer_onboarding_model DROP CONSTRAINT IF EXISTS ck_cobm_status;
ALTER TABLE customer_onboarding_model ADD CONSTRAINT ck_cobm_status
  CHECK (status IN ('PENDING', 'OPENED', 'CANCELED'));

-- 回填：所属流程已完成的，视为已开通；其余保持待处理。
UPDATE customer_onboarding_model m
SET status = 'OPENED'
FROM onboarding_flow f
WHERE f.id = m.flow_id AND f.status = 'COMPLETED';
