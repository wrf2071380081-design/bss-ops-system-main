-- Row-level configuration for new model submissions.
CREATE TABLE IF NOT EXISTS submission_row_with_config (
  id                       bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  submission_id            bigint REFERENCES submission(id) ON DELETE CASCADE,
  standard_model_id        bigint NOT NULL REFERENCES standard_model(id),
  supplier_model_name      varchar(128) NOT NULL,
  test_base_url            varchar(512),
  test_api_key_enc         varchar(512),
  coefficient              numeric(8,4) NOT NULL,
  participate_test         boolean NOT NULL DEFAULT false,
  test_job_id              bigint REFERENCES test_job(id),
  test_report_id           bigint REFERENCES test_report(id),
  row_status               varchar(24) NOT NULL DEFAULT 'PENDING',
  resource_id              bigint REFERENCES resource(id),
  stress_job_id            bigint REFERENCES test_job(id),
  test_fingerprint         varchar(64),
  decision                 varchar(16) NOT NULL DEFAULT 'PENDING',
  decided_at               timestamptz,
  decided_by               bigint,
  connectivity_status      varchar(16),
  connectivity_note        text,
  connectivity_fingerprint varchar(64),
  stress_fingerprint       varchar(64),
  supplier_id              bigint NOT NULL REFERENCES supplier(id) ON DELETE CASCADE,
  name                     varchar(64) NOT NULL,
  enabled                  boolean NOT NULL DEFAULT true,
  sort_order               int NOT NULL DEFAULT 0,
  created_at               timestamptz NOT NULL DEFAULT now(),
  updated_at               timestamptz NOT NULL DEFAULT now(),
  updated_by               bigint,
  protocols                jsonb NOT NULL DEFAULT '[]'::jsonb,
  client_row_id            uuid NOT NULL,
  resource_type            varchar(64),
  region                   varchar(16) NOT NULL,
  CONSTRAINT uk_submission_row_with_config_client UNIQUE (supplier_id, client_row_id),
  CONSTRAINT ck_submission_row_with_config_region CHECK (region IN ('CN', 'OVERSEAS')),
  CONSTRAINT ck_submission_row_with_config_coefficient CHECK (coefficient > 0 AND coefficient <= 1),
  CONSTRAINT ck_submission_row_with_config_decision CHECK (decision IN ('PENDING', 'APPROVED', 'REJECTED')),
  CONSTRAINT ck_submission_row_with_config_protocols CHECK (jsonb_typeof(protocols) = 'array')
);

CREATE INDEX IF NOT EXISTS idx_submission_row_with_config_submission ON submission_row_with_config(submission_id);
CREATE INDEX IF NOT EXISTS idx_submission_row_with_config_model ON submission_row_with_config(standard_model_id);
CREATE INDEX IF NOT EXISTS idx_submission_row_with_config_decision ON submission_row_with_config(submission_id, decision);
CREATE INDEX IF NOT EXISTS idx_submission_row_with_config_supplier ON submission_row_with_config(supplier_id);
