\set ON_ERROR_STOP on
BEGIN;
SELECT pg_advisory_xact_lock(hashtext('bss_local_alert_v93_to_v99'));
LOCK TABLE schema_migrations IN EXCLUSIVE MODE;
DO $$
BEGIN
 IF (SELECT count(*) FROM schema_migrations)<>1 OR NOT EXISTS (SELECT 1 FROM schema_migrations WHERE version=93 AND NOT dirty) THEN
  RAISE EXCEPTION 'Expected clean legacy local alert database v93';
 END IF;
 IF to_regclass('ops_alert_source_incident') IS NULL OR to_regclass('ops_alert_receipt') IS NULL OR to_regclass('ops_owner_binding') IS NULL THEN
  RAISE EXCEPTION 'Expected existing local alert tables';
 END IF;
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='ops_alert_source_incident'::regclass AND contype='p' AND cardinality(conkey)=3) THEN
  RAISE EXCEPTION 'Expected legacy v93 source-to-group primary key';
 END IF;
 IF EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema='public' AND ((table_name='resource' AND column_name='flow_id') OR (table_name='customer_profile' AND column_name='first_region') OR (table_name='customer_onboarding_model' AND column_name IN ('status','cancel_reason')))) THEN
  RAISE EXCEPTION 'Upstream migrations already partially present; inspect database before upgrading';
 END IF;
END $$;
\ir ../migrations/000088_resource_flow_batch.up.sql
\ir ../migrations/000089_resource_state_converge.up.sql
\ir ../migrations/000090_customer_first_region.up.sql
\ir ../migrations/000091_customer_onboarding_model_status.up.sql
UPDATE schema_migrations SET version=99,dirty=false WHERE version=93 AND NOT dirty;
COMMIT;
