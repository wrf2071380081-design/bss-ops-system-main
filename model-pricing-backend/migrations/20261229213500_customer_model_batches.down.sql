-- 回滚前先办结同一正式单上的并行批次。冲突时拒绝回滚，不删除业务数据。
CREATE UNIQUE INDEX IF NOT EXISTS uk_cqa_pending ON customer_quote_approval(customer_quote_id) WHERE status='PENDING';
CREATE UNIQUE INDEX IF NOT EXISTS uk_flow_customer_quote_processing ON onboarding_flow(owner_id,COALESCE(customer_quote_id,0::bigint))
 WHERE kind='CUSTOMER' AND status='PROCESSING';
DROP INDEX IF EXISTS idx_customer_pending_quote;
DROP INDEX IF EXISTS idx_customer_processing_quote;
DROP INDEX IF EXISTS uk_customer_manual_processing;
