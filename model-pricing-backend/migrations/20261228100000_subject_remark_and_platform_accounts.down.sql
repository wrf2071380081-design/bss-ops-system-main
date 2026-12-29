-- 回滚 20261228100000_subject_remark_and_platform_accounts。

DROP INDEX IF EXISTS public.idx_spa_subject_active;
DROP INDEX IF EXISTS public.uk_spa_subject_type_platform_identifier;
DROP TABLE IF EXISTS public.subject_platform_account;

ALTER TABLE public.customer_profile
  DROP COLUMN IF EXISTS internal_remark;
