-- 000085：主体防重（配套字段）+ 合同/授信适用业务平台（v2 任务 02）。
--
-- 本迁移只做**结构**改动：合同加适用平台、授信加平台，并尝试建「只约束首次新建」的唯一索引。
-- 主体名称/编号查重走应用层（见 internal/domain/subject + internal/infra/subjectpg），
-- 因为库里已有历史重复数据，硬唯一索引会把存量数据挡在迁移之外。
--
-- ⚠️ 合同唯一索引**本迁移不建**（2026-11-30 核查，服务器库 model_bss）：
--     SELECT subject_type, subject_id, count(*) FROM contract
--      WHERE version=1 AND status<>'ARCHIVED' GROUP BY 1,2 HAVING count(*)>1;
--     → SUPPLIER / 1008 命中 2 行，id = 1,2（都是 PROCESSING、version=1）
--    按「历史重复原样保留、不合并」的产品口径，索引建不上；
--    唯一性改由应用层 + 主体行锁保证（F12RecordService.CreateContract），
--    迁移注释里的这段就是「为什么没建索引」的凭据。
--    待数据治理把 SUPPLIER/1008 的两条合同归档其一后，再单独出一个迁移补索引：
--      CREATE UNIQUE INDEX uk_contract_subject_v1
--        ON contract(subject_type, subject_id)
--        WHERE version = 1 AND status <> 'ARCHIVED';
--
-- 授信唯一索引**可以建**：platform 是本次新增列，存量行全是 NULL，
--     WHERE version = 1 AND platform IS NOT NULL 在迁移时为空集，
--     且「换版插新行」的续版是 version>1，不会被误杀。

-- ---------------------------------------------------------------
-- 1) 合同：适用业务平台（多选，jsonb 数组）
--    空 = 历史未登记适用范围，不补造。
-- ---------------------------------------------------------------
ALTER TABLE contract
  ADD COLUMN IF NOT EXISTS applies_to_platforms jsonb NULL;

COMMENT ON COLUMN contract.applies_to_platforms IS
  '适用业务平台：["CN"] / ["OVERSEAS"] / ["CN","OVERSEAS"]；NULL=历史未登记（不补造）';

-- ---------------------------------------------------------------
-- 2) 授信：适用业务平台（单选）
--    NULL = 历史未登记。CHECK 复用 region 的 CN/OVERSEAS 词汇，不新造枚举。
-- ---------------------------------------------------------------
ALTER TABLE credit_line
  ADD COLUMN IF NOT EXISTS platform varchar(8) NULL;

ALTER TABLE credit_line
  DROP CONSTRAINT IF EXISTS ck_credit_line_platform;
ALTER TABLE credit_line
  ADD CONSTRAINT ck_credit_line_platform
  CHECK (platform IS NULL OR platform IN ('CN', 'OVERSEAS'));

COMMENT ON COLUMN credit_line.platform IS
  '适用业务平台：CN / OVERSEAS；NULL=历史未登记。同主体同平台最多一条首次登记（version=1）';

-- 只约束「首次新建」：续版是 version>1，不参与索引，所以换版插新行不会被误杀。
CREATE UNIQUE INDEX IF NOT EXISTS uk_credit_subject_platform_v1
  ON credit_line(subject_type, subject_id, platform)
  WHERE version = 1 AND platform IS NOT NULL;

-- ---------------------------------------------------------------
-- 3) 授信的「版本唯一」键要带上 platform
--    000044 建的 uk_credit_line_f12_version(subject_type,subject_id,direction,currency,version)
--    把「同主体不同业务平台的两份授信」也算成重复 —— 与 v2 要求
--    「授信可两份：国内平台 + 海外平台」直接冲突（本地已实测被它挡住）。
--    改成按 platform 分流的两个部分唯一索引：
--      · platform IS NULL（历史行）沿用原口径，防止版本号重复；
--      · platform IS NOT NULL 把 platform 纳入键，同平台同版本仍然唯一。
--    服务器 PG 14 不支持 UNIQUE NULLS NOT DISTINCT，所以用两个部分索引而不是一个。
-- ---------------------------------------------------------------
DROP INDEX IF EXISTS uk_credit_line_f12_version;

CREATE UNIQUE INDEX IF NOT EXISTS uk_credit_line_f12_version_noplatform
  ON credit_line(subject_type, subject_id, direction, currency, version)
  WHERE platform IS NULL;

CREATE UNIQUE INDEX IF NOT EXISTS uk_credit_line_f12_version_platform
  ON credit_line(subject_type, subject_id, direction, currency, platform, version)
  WHERE platform IS NOT NULL;
