CREATE TABLE IF NOT EXISTS model_catalog.capture_assistance (
    candidate_id uuid NOT NULL REFERENCES model_catalog.capture_candidates(id),
    candidate_version bigint NOT NULL,
    baseline_revision bigint NOT NULL,
    field_id text NOT NULL,
    requested_by bigint NOT NULL,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    note jsonb NOT NULL,
    PRIMARY KEY (candidate_id, candidate_version, baseline_revision, field_id)
);
