BEGIN;

-- 已使用新语义时拒绝回滚，避免丢失合同币种或重新启用作废授信。
DO $$
BEGIN
  IF EXISTS (SELECT 1 FROM information_schema.columns
             WHERE table_schema='public' AND table_name='credit_line' AND column_name='status') THEN
    IF EXISTS (SELECT 1 FROM public.credit_line WHERE status <> 'ACTIVE') THEN
      RAISE EXCEPTION 'Cannot roll back: archived credit versions exist';
    END IF;
  END IF;
  IF EXISTS (SELECT 1 FROM information_schema.columns
             WHERE table_schema='public' AND table_name='contract' AND column_name='settlement_currency') THEN
    IF EXISTS (SELECT 1 FROM public.contract WHERE settlement_currency IS NOT NULL) THEN
      RAISE EXCEPTION 'Cannot roll back: contract currencies are recorded';
    END IF;
  END IF;
END $$;

DROP INDEX IF EXISTS public.idx_credit_line_active;
ALTER TABLE public.credit_line DROP CONSTRAINT IF EXISTS ck_credit_line_status;
ALTER TABLE public.credit_line DROP COLUMN IF EXISTS status;
ALTER TABLE public.contract DROP COLUMN IF EXISTS settlement_currency;

COMMIT;
