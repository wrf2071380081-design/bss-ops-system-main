-- 0.4.5 需求 3.2：内部备注名与四平台多账号关联 Schema 准备。
--
-- 变更摘要：
--   1. public.customer_profile：新增 internal_remark（内部备注名，与资料备注 remark 分开保存，
--      允许重复与清空，仅内部可见与搜索）。public.supplier.internal_remark 已在 20261225120000 建列。
--   2. 新建 public.subject_platform_account：供应商与客户共用的四平台多账号关联表
--      （TokenHub 国内 / TokenHub 国外 / TokenMall / SuperToken）。
--      - 同平台、同类企业的当前有效标识唯一（保留原大小写）；
--      - 移除走 deleted_at 软删，释放标识占用同时保留历史可追溯；
--      - 手工录入默认 UNVERIFIED（不代表已核验），重新登记也不沿用原核验结果。
--   说明：因旧表 supplier_platform_service 的 CN / OVERSEAS 无法自动对应到四个具体生产平台，
--      本迁移仅建表、不做自动数据迁移；存量数据由人工按实际平台另行登记。

-- ---------------------------------------------------------------------------
-- 1. public.customer_profile
-- ---------------------------------------------------------------------------
ALTER TABLE public.customer_profile
  ADD COLUMN IF NOT EXISTS internal_remark varchar(128) NULL;

COMMENT ON COLUMN public.customer_profile.internal_remark IS
  '内部备注名（仅内部可见与搜索，允许重复与清空，与资料备注 remark 分开保存）';

-- ---------------------------------------------------------------------------
-- 2. public.subject_platform_account
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS public.subject_platform_account (
  id                  bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  subject_type        varchar(16)  NOT NULL,
  subject_id          bigint       NOT NULL,
  platform            varchar(32)  NOT NULL,
  identifier          varchar(128) NOT NULL,
  verification_status varchar(16)  NOT NULL DEFAULT 'UNVERIFIED',
  created_by          bigint       NULL REFERENCES public.internal_staff(id),
  updated_by          bigint       NULL REFERENCES public.internal_staff(id),
  created_at          timestamptz  NOT NULL DEFAULT now(),
  updated_at          timestamptz  NOT NULL DEFAULT now(),
  deleted_at          timestamptz  NULL,
  CONSTRAINT ck_spa_subject_type CHECK (subject_type IN ('SUPPLIER', 'CUSTOMER')),
  CONSTRAINT ck_spa_subject_id CHECK (subject_id > 0),
  CONSTRAINT ck_spa_platform CHECK (platform IN ('TOKENHUB_CN', 'TOKENHUB_OVERSEAS', 'TOKENMALL', 'SUPERTOKEN')),
  CONSTRAINT ck_spa_identifier_non_empty CHECK (btrim(identifier) <> ''),
  CONSTRAINT ck_spa_verification_status CHECK (verification_status IN ('UNVERIFIED', 'VERIFIED'))
);

COMMENT ON TABLE public.subject_platform_account IS
  '企业（供应商/客户）与四个实际生产平台的账号关联表（支持同平台多账号、软删留痕）';
COMMENT ON COLUMN public.subject_platform_account.subject_type IS
  '企业类型：SUPPLIER=供应商，CUSTOMER=客户';
COMMENT ON COLUMN public.subject_platform_account.subject_id IS
  '对应 supplier.id 或 customer_profile.id';
COMMENT ON COLUMN public.subject_platform_account.platform IS
  '实际生产平台：TOKENHUB_CN / TOKENHUB_OVERSEAS / TOKENMALL / SUPERTOKEN';
COMMENT ON COLUMN public.subject_platform_account.identifier IS
  '平台侧实际标识（保留原大小写）：TokenHub 为账户名称/服务商标识，TokenMall/SuperToken 为用户 ID/渠道 ID';
COMMENT ON COLUMN public.subject_platform_account.verification_status IS
  '核验状态：UNVERIFIED=手工录入待核验，VERIFIED=已核验（手工录入与重登默认 UNVERIFIED）';
COMMENT ON COLUMN public.subject_platform_account.deleted_at IS
  '软删除时间（移除关联不删生产平台真实账号，仅释放本地标识占用）';

-- 同平台、同类企业的当前有效记录唯一（PostgreSQL varchar 默认精确区分大小写）。
CREATE UNIQUE INDEX IF NOT EXISTS uk_spa_subject_type_platform_identifier
  ON public.subject_platform_account (subject_type, platform, identifier)
  WHERE deleted_at IS NULL;

-- 按主体查询有效关联的常规索引。
CREATE INDEX IF NOT EXISTS idx_spa_subject_active
  ON public.subject_platform_account (subject_type, subject_id, platform, id)
  WHERE deleted_at IS NULL;
