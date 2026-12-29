-- 回滚 20261228161000_customer_owner_and_access_platform。
-- 注意：若库中已存在 owner_sales_operator_id IS NULL 的商机记录，恢复 NOT NULL 会报错拒绝回滚（避免破坏数据）。

ALTER TABLE public.customer_resource_link
  DROP CONSTRAINT IF EXISTS ck_crl_actual_platform;

ALTER TABLE public.customer_resource_link
  DROP COLUMN IF EXISTS actual_platform;

ALTER TABLE public.customer_profile
  DROP COLUMN IF EXISTS contact_email,
  DROP COLUMN IF EXISTS contact_phone,
  DROP COLUMN IF EXISTS contact_title,
  DROP COLUMN IF EXISTS owner_assigned_by_admin;

ALTER TABLE public.customer_profile
  ALTER COLUMN owner_sales_operator_id SET NOT NULL;
