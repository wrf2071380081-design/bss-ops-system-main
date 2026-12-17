\set ON_ERROR_STOP on
-- For legacy capture installations only. Never infer the schema from the version alone.
BEGIN;
SET LOCAL lock_timeout = '10s';
LOCK TABLE public.schema_migrations IN EXCLUSIVE MODE;

DO $$
DECLARE
    v bigint;
    pre_roles boolean;
BEGIN
    SELECT version INTO STRICT v FROM public.schema_migrations;
    pre_roles := v BETWEEN 106 AND 108;
    IF (NOT pre_roles AND v NOT BETWEEN 113 AND 115)
       OR EXISTS (SELECT FROM public.schema_migrations WHERE dirty IS NOT FALSE)
       OR (to_regclass('public.internal_staff_position') IS NOT NULL) <> pre_roles
       OR EXISTS (SELECT FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'role' AND column_name = 'data_scope') <> pre_roles
       OR EXISTS (SELECT FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'quote_sheet' AND column_name = 'tech_assignee_id') = pre_roles
       OR EXISTS (SELECT FROM information_schema.columns WHERE table_schema = 'public'
                  AND (table_name, column_name) IN (('credit_line','status'),('contract','settlement_currency')))
    THEN
        RAISE EXCEPTION 'Expected a clean legacy capture v106-v108 or v113-v115 without main credit migration';
    END IF;
    IF EXISTS (
        SELECT FROM unnest(ARRAY['capture_vendors','capture_batches','capture_jobs','capture_candidates','capture_receipts','capture_identities']) AS existing(name)
        WHERE to_regclass('model_catalog.' || name) IS NULL
    ) OR (to_regclass('model_catalog.capture_assistance') IS NOT NULL) <> (v IN (107,108,114,115))
      OR (SELECT count(*) FROM information_schema.columns WHERE table_schema = 'model_catalog' AND table_name = 'capture_vendors' AND column_name IN ('enabled','onboarding'))
         <> (CASE WHEN v IN (108,115) THEN 2 ELSE 0 END)
    THEN
        RAISE EXCEPTION 'Capture tables do not match the recorded legacy version';
    END IF;
END $$;

SELECT version < 109 AS needs_roles, version IN (106,113) AS needs_assistance,
       version IN (106,107,113,114) AS needs_trial FROM public.schema_migrations \gset
\if :needs_roles
\ir ../migrations/000106_approver_flags_from_roles.up.sql
\ir ../migrations/000107_role_consolidation.up.sql
\ir ../migrations/000108_drop_staff_position.up.sql
\ir ../migrations/000109_quote_assignees.up.sql
\ir ../migrations/000110_drop_role_data_scope.up.sql
\ir ../migrations/000111_staff_mobile_optional.up.sql
\ir ../migrations/000112_dedupe_role_grants.up.sql
\endif

-- Inline the body of 000113 without its BEGIN/COMMIT to keep this upgrade atomic.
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

\if :needs_assistance
\ir ../migrations/000115_model_capture_assistance.up.sql
\endif
\if :needs_trial
\ir ../migrations/000116_model_capture_vendor_trial.up.sql
\endif

-- The single legacy marker now denotes one of the newly applied main migrations.
-- Register only the range verified or applied above. Earlier history is independent.
INSERT INTO public.schema_migrations (version, dirty)
SELECT n, false FROM generate_series(CASE WHEN :'needs_roles'::boolean THEN 106 ELSE 113 END, 116) AS n
ON CONFLICT (version) DO NOTHING;
COMMIT;
