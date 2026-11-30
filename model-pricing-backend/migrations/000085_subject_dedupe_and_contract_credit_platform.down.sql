-- 000085 down：撤掉授信平台、合同适用平台。
DROP INDEX IF EXISTS uk_credit_subject_platform_v1;

ALTER TABLE credit_line DROP CONSTRAINT IF EXISTS ck_credit_line_platform;
ALTER TABLE credit_line DROP COLUMN IF EXISTS platform;

ALTER TABLE contract DROP COLUMN IF EXISTS applies_to_platforms;

DROP INDEX IF EXISTS uk_credit_line_f12_version_platform;
DROP INDEX IF EXISTS uk_credit_line_f12_version_noplatform;
CREATE UNIQUE INDEX IF NOT EXISTS uk_credit_line_f12_version
  ON public.credit_line(subject_type, subject_id, direction, currency, version);
