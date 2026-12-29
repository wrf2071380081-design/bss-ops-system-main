-- 0.4.5 需求 3.1：客户责任人可空、超管指定标记、联系人档案字段及客户开通实际平台列。
--
-- 变更摘要：
--   1. public.customer_profile：
--      - owner_sales_operator_id 放宽为可空（新增商机不指定销售负责人、不产生责任人）；
--      - 新增 owner_assigned_by_admin（标记是否由超级管理员明确指定，首次分派运营时保留原指定）；
--      - 新增 contact_title / contact_phone / contact_email（联系人、职务、联系方式统一在档案维护）。
--   2. public.customer_resource_link：
--      - 新增 actual_platform（四个实际生产平台枚举：TOKENHUB_CN / TOKENHUB_OVERSEAS / TOKENMALL / SUPERTOKEN），
--        存量有效开通记录保留 NULL（客户列表显示「待核对」，不臆测补填）。

-- ---------------------------------------------------------------------------
-- 1. public.customer_profile
-- ---------------------------------------------------------------------------
ALTER TABLE public.customer_profile
  ALTER COLUMN owner_sales_operator_id DROP NOT NULL;

ALTER TABLE public.customer_profile
  ADD COLUMN IF NOT EXISTS owner_assigned_by_admin boolean     NOT NULL DEFAULT false,
  ADD COLUMN IF NOT EXISTS contact_title           varchar(64) NULL,
  ADD COLUMN IF NOT EXISTS contact_phone           varchar(32) NULL,
  ADD COLUMN IF NOT EXISTS contact_email           varchar(128) NULL;

COMMENT ON COLUMN public.customer_profile.owner_sales_operator_id IS
  '客户长期责任人（internal_staff.id）；商机建档为空，首次有效分派接入运营或由超级管理员指定后落定';
COMMENT ON COLUMN public.customer_profile.owner_assigned_by_admin IS
  '当前客户责任人是否由超级管理员明确指定（true 时首次分派接入运营不覆盖）';
COMMENT ON COLUMN public.customer_profile.contact_title IS
  '客户联系人职务（在客户档案维护）';
COMMENT ON COLUMN public.customer_profile.contact_phone IS
  '客户联系人电话（在客户档案维护）';
COMMENT ON COLUMN public.customer_profile.contact_email IS
  '客户联系人邮箱（在客户档案维护）';

-- ---------------------------------------------------------------------------
-- 2. public.customer_resource_link
-- ---------------------------------------------------------------------------
ALTER TABLE public.customer_resource_link
  ADD COLUMN IF NOT EXISTS actual_platform varchar(32) NULL;

COMMENT ON COLUMN public.customer_resource_link.actual_platform IS
  '实际开通生产平台：TOKENHUB_CN / TOKENHUB_OVERSEAS / TOKENMALL / SUPERTOKEN；存量缺记录为 NULL（展示为待核对）';

DO $$
BEGIN
  IF NOT EXISTS (
    SELECT 1
      FROM pg_constraint
     WHERE conrelid = 'public.customer_resource_link'::regclass
       AND conname = 'ck_crl_actual_platform'
  ) THEN
    ALTER TABLE public.customer_resource_link
      ADD CONSTRAINT ck_crl_actual_platform
      CHECK (
        actual_platform IS NULL
        OR actual_platform IN ('TOKENHUB_CN', 'TOKENHUB_OVERSEAS', 'TOKENMALL', 'SUPERTOKEN')
      );
  END IF;
END $$;
