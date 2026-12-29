BEGIN;

-- Keep the input scale for new drafts so submission can distinguish 0.750 from
-- 0.7500. Existing fixed-scale values were padded by PostgreSQL.
DO $$
BEGIN
  IF EXISTS (
    SELECT 1 FROM pg_attribute
    WHERE attrelid='public.submission_row_with_config'::regclass
      AND attname='coefficient' AND atttypmod>=0
  ) THEN
    ALTER TABLE public.submission_row_with_config ALTER COLUMN coefficient TYPE numeric;
    UPDATE public.submission_row_with_config AS r
    SET coefficient=trim_scale(r.coefficient)
    WHERE r.client_row_id IS NOT NULL
      AND (r.submission_id IS NULL OR EXISTS (
        SELECT 1 FROM public.submission h WHERE h.id=r.submission_id AND h.kind='MODEL_NEW'
          AND h.status IN ('DRAFT','WITHDRAWN','REJECTED','PENDING_TEST')
      ));
  END IF;
END $$;

ALTER TABLE public.submission_row_with_config
  DROP CONSTRAINT IF EXISTS ck_submission_row_with_config_coefficient,
  ADD CONSTRAINT ck_submission_row_with_config_coefficient
    CHECK (coefficient >= 0 AND coefficient <= 1 AND scale(coefficient) <= 4);

ALTER TABLE public.resource
  DROP CONSTRAINT IF EXISTS ck_resource_coefficient,
  ADD CONSTRAINT ck_resource_coefficient
    CHECK (coefficient <= 1 AND (coefficient > 0 OR
      (coefficient = 0 AND state = 'PENDING_TEST' AND NOT ever_admitted AND flow_id IS NULL)));

COMMIT;
