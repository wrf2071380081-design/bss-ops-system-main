\set ON_ERROR_STOP on
BEGIN;
SET LOCAL lock_timeout = '10s';
LOCK TABLE public.schema_migrations IN EXCLUSIVE MODE;

DO $$
DECLARE
    legacy_version bigint;
BEGIN
    SELECT version INTO STRICT legacy_version FROM public.schema_migrations;
    IF legacy_version NOT BETWEEN 106 AND 108 OR EXISTS (SELECT FROM public.schema_migrations WHERE dirty)
       OR to_regclass('public.internal_staff_position') IS NULL
       OR NOT EXISTS (SELECT FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'role' AND column_name = 'data_scope')
       OR EXISTS (SELECT FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'quote_sheet' AND column_name = 'tech_assignee_id')
    THEN
        RAISE EXCEPTION 'Expected clean legacy model capture v106-v108 before main role migrations';
    END IF;
    IF EXISTS (
        SELECT FROM unnest(ARRAY['capture_vendors','capture_batches','capture_jobs','capture_candidates','capture_receipts','capture_identities']) AS existing(name)
        WHERE to_regclass('model_catalog.' || name) IS NULL
    ) OR (to_regclass('model_catalog.capture_assistance') IS NOT NULL) <> (legacy_version >= 107)
      OR (SELECT count(*) FROM information_schema.columns WHERE table_schema = 'model_catalog' AND table_name = 'capture_vendors' AND column_name IN ('enabled','onboarding'))
         <> (CASE WHEN legacy_version = 108 THEN 2 ELSE 0 END)
    THEN
        RAISE EXCEPTION 'Capture tables do not match the recorded legacy version';
    END IF;
END $$;

SELECT version < 107 AS needs_assistance, version < 108 AS needs_trial FROM public.schema_migrations \gset
\ir ../migrations/000106_approver_flags_from_roles.up.sql
\ir ../migrations/000107_role_consolidation.up.sql
\ir ../migrations/000108_drop_staff_position.up.sql
\ir ../migrations/000109_quote_assignees.up.sql
\ir ../migrations/000110_drop_role_data_scope.up.sql
\ir ../migrations/000111_staff_mobile_optional.up.sql
\ir ../migrations/000112_dedupe_role_grants.up.sql
\if :needs_assistance
\ir ../migrations/000114_model_capture_assistance.up.sql
\endif
\if :needs_trial
\ir ../migrations/000115_model_capture_vendor_trial.up.sql
\endif

UPDATE public.schema_migrations SET version = 115 WHERE version BETWEEN 106 AND 108 AND NOT dirty;
COMMIT;
