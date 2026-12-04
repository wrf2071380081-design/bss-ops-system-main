\set ON_ERROR_STOP on
BEGIN;
SELECT pg_advisory_xact_lock(hashtext('bss_local_alert_v89_to_v91'));
DO $$
BEGIN
 IF NOT EXISTS (SELECT 1 FROM schema_migrations WHERE version=89 AND NOT dirty) OR (SELECT count(*) FROM schema_migrations)<>1 THEN
  RAISE EXCEPTION 'Expected clean legacy alert database v89';
 END IF;
 IF to_regclass('ops_owner_binding') IS NULL OR to_regclass('ops_alert_receipt') IS NULL OR to_regclass('ops_alert_channel_sections') IS NULL THEN
  RAISE EXCEPTION 'Legacy alert schema is incomplete';
 END IF;
 IF NOT EXISTS (SELECT 1 FROM pg_indexes WHERE indexname='ops_alert_group_active' AND indexdef LIKE '%RECOVERED%') THEN
  RAISE EXCEPTION 'Legacy V2 alert closure index is missing';
 END IF;
 IF NOT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema='public' AND table_name='supplier' AND column_name='tax_rate' AND numeric_scale=2) OR EXISTS (SELECT 1 FROM pg_constraint WHERE conname='ck_supplier_tax_rate') THEN
  RAISE EXCEPTION 'Unexpected supplier tax schema; do not convert twice';
 END IF;
 IF EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema='public' AND table_name='supplier_test_config_group' AND column_name='protocols') THEN
  RAISE EXCEPTION 'Protocol migration already present; inspect version history';
 END IF;
END $$;
\ir ../migrations/000086_supplier_tax_rate_ratio.up.sql
\ir ../migrations/000087_supplier_test_config_group_protocols.up.sql
UPDATE schema_migrations SET version=91,dirty=false WHERE version=89 AND NOT dirty;
COMMIT;
