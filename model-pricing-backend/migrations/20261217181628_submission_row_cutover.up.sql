BEGIN;

LOCK TABLE submission, submission_row, supplier_test_config_group, submission_row_with_config IN SHARE ROW EXCLUSIVE MODE;

-- Keep historical row IDs because approval logs and resource snapshots refer to them.
-- Only conflicting new drafts move, before the new submission flow can submit them.
DO $$ BEGIN
  IF EXISTS (
    SELECT 1 FROM submission_row_with_config n JOIN submission_row old ON old.id=n.id
    JOIN submission s ON s.id=n.submission_id
    WHERE s.submitted_at IS NOT NULL OR s.status NOT IN ('DRAFT','REJECTED','WITHDRAWN')
  ) THEN
    RAISE EXCEPTION 'A non-draft row has a conflicting ID; reconcile its references before cutover';
  END IF;
END $$;

SELECT setval(pg_get_serial_sequence('submission_row_with_config','id'),
  GREATEST(COALESCE((SELECT max(id) FROM submission_row),0),
           COALESCE((SELECT max(id) FROM submission_row_with_config),0),
           nextval(pg_get_serial_sequence('submission_row_with_config','id'))), true);

WITH moved AS (
  UPDATE submission_row_with_config n SET id=DEFAULT
  WHERE EXISTS (SELECT 1 FROM submission_row old WHERE old.id=n.id)
  RETURNING n.submission_id
)
UPDATE submission s SET revision=revision+1,updated_at=now()
WHERE s.id IN (SELECT submission_id FROM moved);

-- Production scope keeps the existing reuse boundaries and does not contain test credentials.
CREATE TABLE supplier_production_scope (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  supplier_id bigint NOT NULL REFERENCES supplier(id),
  name varchar(128) NOT NULL,
  resource_id bigint UNIQUE REFERENCES resource(id) ON DELETE SET NULL,
  UNIQUE (supplier_id,id)
);
INSERT INTO supplier_production_scope (id,supplier_id,name) OVERRIDING SYSTEM VALUE
SELECT id,supplier_id,name FROM supplier_test_config_group;
SELECT setval(pg_get_serial_sequence('supplier_production_scope','id'),
              GREATEST(COALESCE((SELECT max(id) FROM supplier_production_scope),0),1),
              EXISTS(SELECT 1 FROM supplier_production_scope));

ALTER TABLE supplier_formal_config DROP CONSTRAINT IF EXISTS supplier_formal_config_config_group_id_fkey;
ALTER TABLE supplier_formal_config ADD CONSTRAINT supplier_formal_config_production_scope_fkey
  FOREIGN KEY (supplier_id,config_group_id) REFERENCES supplier_production_scope(supplier_id,id);
ALTER TABLE submission_row_with_config ADD COLUMN production_scope_id bigint REFERENCES supplier_production_scope(id);

-- Allocate scopes for rows already tested with the new form before enabling submit.
INSERT INTO supplier_production_scope (supplier_id,name,resource_id)
SELECT DISTINCT ON (r.resource_id) r.supplier_id,r.name,r.resource_id
FROM submission_row_with_config r JOIN submission s ON s.id=r.submission_id
WHERE s.kind='MODEL_NEW' AND r.resource_id IS NOT NULL ORDER BY r.resource_id,r.id;
UPDATE submission_row_with_config r SET production_scope_id=p.id
FROM supplier_production_scope p WHERE p.resource_id=r.resource_id;

INSERT INTO submission_row_with_config (
  id,submission_id,standard_model_id,supplier_model_name,test_base_url,test_api_key_enc,
  coefficient,participate_test,test_job_id,test_report_id,row_status,resource_id,stress_job_id,
  test_fingerprint,decision,decided_at,decided_by,connectivity_status,connectivity_note,
  connectivity_fingerprint,stress_fingerprint,supplier_id,name,enabled,created_at,updated_at,
  protocols,client_row_id,region,production_scope_id
) OVERRIDING SYSTEM VALUE
SELECT old.id,old.submission_id,old.standard_model_id,old.supplier_model_name,
  COALESCE(NULLIF(old.test_base_url,''),g.base_url),COALESCE(NULLIF(old.test_api_key_enc,''),g.api_key_enc),
  old.coefficient,old.participate_test,old.test_job_id,old.test_report_id,old.row_status,old.resource_id,
  old.stress_job_id,old.test_fingerprint,old.decision,old.decided_at,old.decided_by,old.connectivity_status,
  old.connectivity_note,old.connectivity_fingerprint,old.stress_fingerprint,s.supplier_id,
  COALESCE(g.name,left(old.supplier_model_name,64)),COALESCE(g.enabled,true),s.created_at,s.updated_at,
  COALESCE(g.protocols,'[]'::jsonb),gen_random_uuid(),s.region,g.id
FROM submission_row old
JOIN submission s ON s.id=old.submission_id
LEFT JOIN supplier_test_config_group g ON g.id=old.test_config_group_id AND g.supplier_id=s.supplier_id;

CREATE INDEX idx_submission_row_with_config_resource ON submission_row_with_config(resource_id,id DESC);
COMMIT;
