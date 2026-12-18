CREATE TABLE IF NOT EXISTS supplier_submission_report (
  id uuid PRIMARY KEY,
  submission_id bigint NOT NULL REFERENCES submission(id),
  row_id bigint NOT NULL,
  supplier_id bigint NOT NULL REFERENCES supplier(id),
  submitted_revision bigint NOT NULL,
  object_key text NOT NULL UNIQUE,
  file_name text NOT NULL,
  size_bytes bigint NOT NULL CHECK (size_bytes BETWEEN 0 AND 5242880),
  uploaded_by bigint NOT NULL,
  uploader_name text NOT NULL,
  uploaded_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_supplier_submission_report_row
  ON supplier_submission_report (submission_id, row_id, submitted_revision);
