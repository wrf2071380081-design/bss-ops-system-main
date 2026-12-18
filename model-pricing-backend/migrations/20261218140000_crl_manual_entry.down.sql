-- 回滚需求 08 的索引与补录标记列。
DROP INDEX IF EXISTS public.idx_crl_customer_state;

ALTER TABLE public.customer_resource_link DROP COLUMN IF EXISTS manual_entry;
