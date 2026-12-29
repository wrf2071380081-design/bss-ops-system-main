-- 0.4.5 需求 2.1：供应商自主注册与内部代开户（一并开户）Schema 准备。
--
-- 变更摘要：
--   1. supplier：新增注册国家/地区（ISO 3166-1 alpha-2）、锁定部署节点、内部备注名、
--      以及内部代开户授权确认记录；移除阻碍「同名不同码独立开户」的历史唯一索引 uk_supplier_name_region。
--   2. account：新增已验证登录 phone / email（按门户空间唯一）与首次登录强制改密标记 must_change_password，
--      并安全回填存量 SUPPLIER 账号的 phone / email。
--   3. supplier_qualification：新增 uploaded_by_name（上传人姓名快照，兼容供应商门户与内部经办人）。

-- ---------------------------------------------------------------------------
-- 1. public.supplier
-- ---------------------------------------------------------------------------
ALTER TABLE public.supplier
  ADD COLUMN IF NOT EXISTS registration_country varchar(2)  NULL,
  ADD COLUMN IF NOT EXISTS deployment_node      varchar(16) NULL,
  ADD COLUMN IF NOT EXISTS internal_remark      varchar(128) NULL,
  ADD COLUMN IF NOT EXISTS auth_confirmed       boolean     NOT NULL DEFAULT false,
  ADD COLUMN IF NOT EXISTS auth_operator_id     bigint      NULL REFERENCES public.internal_staff(id),
  ADD COLUMN IF NOT EXISTS auth_confirmed_at    timestamptz NULL;

COMMENT ON COLUMN public.supplier.registration_country IS
  '注册国家或地区（ISO 3166-1 alpha-2 两位大写码，如 CN/HK/SG/US）；历史存量可为空';
COMMENT ON COLUMN public.supplier.deployment_node IS
  '开户时选择并锁定的部署节点：CN=国内节点，OVERSEAS=海外节点';
COMMENT ON COLUMN public.supplier.internal_remark IS
  '内部备注名（仅内部可见与搜索，允许重复与清空，与资料备注 remark 分开保存）';
COMMENT ON COLUMN public.supplier.auth_confirmed IS
  '内部代开户时是否已确认获得供应商授权';
COMMENT ON COLUMN public.supplier.auth_operator_id IS
  '内部代开户经办人（internal_staff.id）；供应商自主注册为 NULL';
COMMENT ON COLUMN public.supplier.auth_confirmed_at IS
  '内部代开户授权确认时间；供应商自主注册为 NULL';

DO $$
BEGIN
  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint WHERE conname = 'ck_supplier_registration_country'
  ) THEN
    ALTER TABLE public.supplier
      ADD CONSTRAINT ck_supplier_registration_country
      CHECK (registration_country IS NULL OR registration_country ~ '^[A-Z]{2}$');
  END IF;

  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint WHERE conname = 'ck_supplier_deployment_node'
  ) THEN
    ALTER TABLE public.supplier
      ADD CONSTRAINT ck_supplier_deployment_node
      CHECK (deployment_node IS NULL OR deployment_node IN ('CN', 'OVERSEAS'));
  END IF;
END $$;

-- 需求 2.1：企业注册编号全域查重，同名不同码允许独立开户。
-- 移除 000033 遗留的 (name, region) 唯一索引，避免同名不同码被数据库拒绝。
DROP INDEX IF EXISTS public.uk_supplier_name_region;

-- ---------------------------------------------------------------------------
-- 2. public.account
-- ---------------------------------------------------------------------------
ALTER TABLE public.account
  ADD COLUMN IF NOT EXISTS phone                varchar(32)  NULL,
  ADD COLUMN IF NOT EXISTS email                varchar(128) NULL,
  ADD COLUMN IF NOT EXISTS must_change_password boolean      NOT NULL DEFAULT false;

COMMENT ON COLUMN public.account.phone IS
  '已验证的登录手机号（按 portal_type 唯一）';
COMMENT ON COLUMN public.account.email IS
  '已验证的登录邮箱（按 portal_type 大小写不敏感唯一）';
COMMENT ON COLUMN public.account.must_change_password IS
  '是否要求首次登录修改初始密码（内部代开户置 true，自主注册置 false）';

-- 安全回填存量供应商账号的 phone / email（原 uk_portal_login 已保证 login_id 在同门户唯一）。
UPDATE public.account
   SET phone = btrim(login_id)
 WHERE portal_type = 'SUPPLIER'
   AND phone IS NULL
   AND login_id IS NOT NULL
   AND btrim(login_id) <> ''
   AND position('@' in login_id) = 0;

UPDATE public.account
   SET email = lower(btrim(login_id))
 WHERE portal_type = 'SUPPLIER'
   AND email IS NULL
   AND login_id IS NOT NULL
   AND position('@' in login_id) > 1;

CREATE UNIQUE INDEX IF NOT EXISTS uk_account_portal_phone
  ON public.account (portal_type, phone)
  WHERE phone IS NOT NULL AND phone <> '';

CREATE UNIQUE INDEX IF NOT EXISTS uk_account_portal_email
  ON public.account (portal_type, lower(email))
  WHERE email IS NOT NULL AND email <> '';

-- ---------------------------------------------------------------------------
-- 3. public.supplier_qualification
-- ---------------------------------------------------------------------------
ALTER TABLE public.supplier_qualification
  ADD COLUMN IF NOT EXISTS uploaded_by_name varchar(64) NULL;

COMMENT ON COLUMN public.supplier_qualification.uploaded_by_name IS
  '上传人员姓名快照（内部经办人或供应商联系人）';
