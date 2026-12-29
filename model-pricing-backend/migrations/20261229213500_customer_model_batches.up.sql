-- 按客户锁定 customer_profile 后，对待审行与办理明细按模型互斥。
-- 同一正式单的不同模型可以分别申请。无报价的旧流程仍按客户唯一。
DROP INDEX IF EXISTS uk_cqa_pending;
DROP INDEX IF EXISTS uk_flow_customer_quote_processing;
CREATE UNIQUE INDEX IF NOT EXISTS uk_customer_manual_processing ON onboarding_flow(owner_id)
 WHERE kind='CUSTOMER' AND status='PROCESSING' AND customer_quote_id IS NULL;
CREATE INDEX IF NOT EXISTS idx_customer_pending_quote ON customer_quote_approval(customer_quote_id)
 WHERE status='PENDING';
CREATE INDEX IF NOT EXISTS idx_customer_processing_quote ON onboarding_flow(owner_id,customer_quote_id)
 WHERE kind='CUSTOMER' AND status='PROCESSING';
