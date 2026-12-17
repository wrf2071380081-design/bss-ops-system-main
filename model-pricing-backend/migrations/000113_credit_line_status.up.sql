BEGIN;

ALTER TABLE public.credit_line
  ADD COLUMN IF NOT EXISTS status varchar(16) NOT NULL DEFAULT 'ACTIVE';
COMMENT ON COLUMN public.credit_line.status IS
  'ACTIVE=有效版本，ARCHIVED=作废版本；先取完整版本链最大版本，再判断状态';
-- 值域用 CHECK 兜住：多一个状态词就会让所有读取点的 CASE 静默漏判。
ALTER TABLE public.credit_line DROP CONSTRAINT IF EXISTS ck_credit_line_status;
ALTER TABLE public.credit_line
  ADD CONSTRAINT ck_credit_line_status CHECK (status IN ('ACTIVE','ARCHIVED'));
CREATE INDEX IF NOT EXISTS idx_credit_line_active
  ON public.credit_line(subject_type, subject_id, currency, platform)
  WHERE status = 'ACTIVE';

ALTER TABLE public.contract
  ADD COLUMN IF NOT EXISTS settlement_currency varchar(3);
COMMENT ON COLUMN public.contract.settlement_currency IS
  '合同结算币种；NULL=币种未记录，不从主体币种推断';

COMMIT;
