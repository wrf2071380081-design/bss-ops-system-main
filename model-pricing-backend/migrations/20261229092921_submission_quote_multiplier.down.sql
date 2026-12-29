BEGIN;

-- A rollback must not silently replace a draft's zero with a commercial quote.
ALTER TABLE public.resource
  DROP CONSTRAINT IF EXISTS ck_resource_coefficient,
  ADD CONSTRAINT ck_resource_coefficient CHECK (coefficient > 0 AND coefficient <= 1);

ALTER TABLE public.submission_row_with_config
  DROP CONSTRAINT IF EXISTS ck_submission_row_with_config_coefficient,
  ALTER COLUMN coefficient TYPE numeric(8,4),
  ADD CONSTRAINT ck_submission_row_with_config_coefficient CHECK (coefficient > 0 AND coefficient <= 1);

COMMIT;
