-- Shared collection owns its own data and never changes the supplier schema.
CREATE TABLE IF NOT EXISTS model_catalog.capture_vendors (
    id text PRIMARY KEY,
    label text NOT NULL,
    companies text[] NOT NULL DEFAULT '{}',
    namespaces text[] NOT NULL DEFAULT '{}'
);

CREATE TABLE IF NOT EXISTS model_catalog.capture_batches (
    id uuid PRIMARY KEY,
    actor bigint NOT NULL,
    source text NOT NULL,
    scope jsonb NOT NULL,
    plan_id text,
    scheduled_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp()
);

CREATE TABLE IF NOT EXISTS model_catalog.capture_jobs (
    batch_id uuid NOT NULL REFERENCES model_catalog.capture_batches(id),
    vendor text NOT NULL,
    model_ids text[] NOT NULL DEFAULT '{}',
    status text NOT NULL DEFAULT 'QUEUED',
    attempt uuid,
    lease_until timestamptz,
    summary text NOT NULL DEFAULT '',
    snapshot jsonb,
    result_digest text,
    finished_at timestamptz,
    PRIMARY KEY (batch_id, vendor)
);
CREATE INDEX IF NOT EXISTS capture_jobs_queued ON model_catalog.capture_jobs (status, lease_until);

CREATE TABLE IF NOT EXISTS model_catalog.capture_candidates (
    id uuid PRIMARY KEY,
    batch_id uuid NOT NULL,
    vendor text NOT NULL,
    native_id text NOT NULL,
    model_name text NOT NULL,
    version bigint NOT NULL DEFAULT 1,
    status text NOT NULL,
    profile jsonb NOT NULL,
    sync_status text NOT NULL DEFAULT 'none',
    reviewer text NOT NULL DEFAULT '',
    reviewed_at timestamptz,
    sync_message text NOT NULL DEFAULT '',
    FOREIGN KEY (batch_id, vendor) REFERENCES model_catalog.capture_jobs (batch_id, vendor)
);
CREATE INDEX IF NOT EXISTS capture_candidates_by_batch ON model_catalog.capture_candidates (batch_id, vendor, id);
CREATE INDEX IF NOT EXISTS capture_pending_candidates ON model_catalog.capture_candidates (vendor, batch_id)
WHERE status IN ('pending','partial');

CREATE TABLE IF NOT EXISTS model_catalog.capture_receipts (
    candidate_id uuid NOT NULL REFERENCES model_catalog.capture_candidates(id),
    actor bigint NOT NULL,
    request_id uuid NOT NULL,
    operation jsonb NOT NULL,
    result jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (candidate_id, actor, request_id)
);

CREATE TABLE IF NOT EXISTS model_catalog.capture_identities (
    vendor text NOT NULL,
    native_id text NOT NULL,
    standard_model_id bigint NOT NULL,
    confirmed_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (vendor, native_id)
);
