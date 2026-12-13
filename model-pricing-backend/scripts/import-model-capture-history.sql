-- Run with psql from the directory containing model-capture-history.json.
-- The file is the one-line, read-only export of the same environment's Agent
-- shared catalogue. Quiesce the old worker before exporting. The legacy BSS
-- history has separate visibility rules and stays in its original tables.
\set ON_ERROR_STOP on
BEGIN;

CREATE TEMP TABLE model_capture_import(payload jsonb NOT NULL) ON COMMIT DROP;
\copy model_capture_import(payload) FROM 'model-capture-history.json' WITH (FORMAT csv, DELIMITER E'\t', QUOTE E'\x01', ESCAPE E'\x01')

DO $$
BEGIN
    IF (SELECT count(*) FROM model_capture_import) <> 1 OR EXISTS (
        SELECT 1
        FROM model_capture_import
        CROSS JOIN unnest(ARRAY['shared_batches','shared_snapshots','shared_candidates','shared_batch_items','shared_receipts']) AS parts(key)
        WHERE jsonb_typeof(payload->parts.key) IS DISTINCT FROM 'array'
    ) THEN
        RAISE EXCEPTION 'Expected one shared catalog export';
    END IF;
END $$;

CREATE TEMP VIEW imported_capture_batches AS
SELECT b.* FROM model_capture_import,
jsonb_to_recordset(payload->'shared_batches') AS b(
    id uuid, actor bigint, source text, scope jsonb, created_at timestamptz, status text, summary text
);

CREATE TEMP VIEW imported_capture_snapshots AS
SELECT s.* FROM model_capture_import,
jsonb_to_recordset(payload->'shared_snapshots') AS s(
    batch_id uuid, vendor text, status text, summary text, snapshot jsonb, collected_at timestamptz
);

CREATE TEMP VIEW imported_capture_candidates AS
SELECT c.* FROM model_capture_import,
jsonb_to_recordset(payload->'shared_candidates') AS c(
    id uuid, batch_id uuid, version bigint, status text, profile jsonb, reviewer text, reviewed_at timestamptz,
    sync_status text, sync_message text, synced_id text, synced_revision text
);

-- A native BSS batch must not be mistaken for an earlier import.
DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM imported_capture_batches a JOIN model_catalog.capture_batches b ON b.id=a.id
        WHERE ROW(b.actor,b.source,b.scope,b.created_at)
            IS DISTINCT FROM ROW(coalesce(a.actor,0),a.source,a.scope,a.created_at)
    ) THEN
        RAISE EXCEPTION 'Capture batch collides with a different request';
    END IF;
END $$;

INSERT INTO model_catalog.capture_batches(id,actor,source,scope,created_at)
SELECT id,coalesce(actor,0),source,scope,created_at FROM imported_capture_batches
ON CONFLICT (id) DO NOTHING;

INSERT INTO model_catalog.capture_jobs(batch_id,vendor,status,summary,finished_at,snapshot)
SELECT s.batch_id,s.vendor,
       CASE WHEN s.status IN ('SUCCEEDED','PARTIAL','FAILED') THEN s.status ELSE 'FAILED' END,
       coalesce(s.summary,''),s.collected_at,s.snapshot
FROM imported_capture_snapshots s
ON CONFLICT (batch_id,vendor) DO NOTHING;

INSERT INTO model_catalog.capture_jobs(batch_id,vendor,status,summary,finished_at)
SELECT b.id, coalesce(nullif(b.scope->>'vendor',''),'legacy'), 'FAILED',
       coalesce(nullif(b.summary,''),'旧任务尚未回传结果，可重新抓取'), b.created_at
FROM imported_capture_batches b
WHERE NOT EXISTS (SELECT 1 FROM model_catalog.capture_jobs j WHERE j.batch_id=b.id)
ON CONFLICT (batch_id,vendor) DO NOTHING;

INSERT INTO model_catalog.capture_jobs(batch_id,vendor,status,summary)
SELECT DISTINCT ON (c.batch_id,c.profile->>'vendor') c.batch_id,c.profile->>'vendor','SUCCEEDED','已导入旧候选'
FROM imported_capture_candidates c
ON CONFLICT (batch_id,vendor) DO NOTHING;

INSERT INTO model_catalog.capture_candidates(
    id,batch_id,vendor,native_id,model_name,version,status,profile,sync_status,reviewer,reviewed_at,sync_message
)
SELECT c.id,c.batch_id,c.profile->>'vendor',coalesce(c.profile->>'nativeId',''),
    coalesce(nullif(c.profile->>'modelName',''),c.profile->>'nativeId','待核对模型'),
    c.version,c.status,
    (c.profile - 'revision') || jsonb_build_object(
        'revision', CASE WHEN c.profile->>'revision' ~ '^[0-9]{1,18}$' THEN (c.profile->>'revision')::bigint ELSE 0 END,
        'legacyRevision',c.profile->'revision',
        'legacySyncedID',c.synced_id,
        'legacySyncedRevision',c.synced_revision,
        'legacyBatchIDs',coalesce((
            SELECT jsonb_agg(link.batch_id ORDER BY link.batch_id)
            FROM model_capture_import,
            jsonb_to_recordset(payload->'shared_batch_items') AS link(batch_id uuid,candidate_id uuid)
            WHERE link.candidate_id=c.id
        ),'[]'::jsonb)
    ),
    coalesce(c.sync_status,'none'),coalesce(c.reviewer,''),c.reviewed_at,coalesce(c.sync_message,'')
FROM imported_capture_candidates c
ON CONFLICT (id) DO NOTHING;

INSERT INTO model_catalog.capture_receipts(candidate_id,actor,request_id,operation,result,created_at)
SELECT r.candidate_id,r.actor,r.request_id,r.operation,r.result,r.decided_at
FROM model_capture_import,
jsonb_to_recordset(payload->'shared_receipts') AS r(
    candidate_id uuid, actor bigint, request_id uuid, operation jsonb, result jsonb, decided_at timestamptz
)
ON CONFLICT (candidate_id,actor,request_id) DO NOTHING;

COMMIT;
