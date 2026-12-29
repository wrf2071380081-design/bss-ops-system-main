-- 回滚 20261225120000_supplier_onboarding_account。
-- 注意：若库中已存在「同名同 region」的新开户供应商，重建 uk_supplier_name_region 会报错拒绝回滚（避免静默破坏数据）。

ALTER TABLE public.supplier_qualification
  DROP COLUMN IF EXISTS uploaded_by_name;

DROP INDEX IF EXISTS public.uk_account_portal_email;
DROP INDEX IF EXISTS public.uk_account_portal_phone;

ALTER TABLE public.account
  DROP COLUMN IF EXISTS must_change_password,
  DROP COLUMN IF EXISTS email,
  DROP COLUMN IF EXISTS phone;

ALTER TABLE public.supplier
  DROP CONSTRAINT IF EXISTS ck_supplier_deployment_node,
  DROP CONSTRAINT IF EXISTS ck_supplier_registration_country;

ALTER TABLE public.supplier
  DROP COLUMN IF EXISTS auth_confirmed_at,
  DROP COLUMN IF EXISTS auth_operator_id,
  DROP COLUMN IF EXISTS auth_confirmed,
  DROP COLUMN IF EXISTS internal_remark,
  DROP COLUMN IF EXISTS deployment_node,
  DROP COLUMN IF EXISTS registration_country;

CREATE UNIQUE INDEX IF NOT EXISTS uk_supplier_name_region
  ON public.supplier (name, region);
