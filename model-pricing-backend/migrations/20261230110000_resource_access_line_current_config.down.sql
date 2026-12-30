-- Restore version 1 from the current settings. Removed snapshots cannot be reconstructed.
-- Refuse rollback if it would misrepresent reports from previous settings.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM public.test_job WHERE access_line_id IS NOT NULL AND NOT access_line_test_current) THEN
        RAISE EXCEPTION 'Cannot restore configuration versioning with historical access-line tests';
    END IF;
END;
$$;

CREATE TABLE IF NOT EXISTS public.resource_access_line_version (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    line_id bigint NOT NULL,
    resource_id bigint NOT NULL,
    version bigint NOT NULL CHECK (version > 0),
    supplier_model_id varchar(128) NOT NULL CHECK (btrim(supplier_model_id) <> ''),
    base_url text NOT NULL CHECK (btrim(base_url) <> ''),
    protocols jsonb CHECK (protocols IS NULL OR jsonb_typeof(protocols) = 'array'),
    sealed_api_key text CHECK (sealed_api_key IS NULL OR btrim(sealed_api_key) <> ''),
    origin_row_id bigint REFERENCES public.submission_row_with_config(id),
    origin_row_version bigint CHECK (origin_row_version > 0),
    legacy_formal_config_id bigint REFERENCES public.supplier_formal_config(id),
    legacy_formal_config_revision bigint CHECK (legacy_formal_config_revision > 0),
    created_at timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (line_id, resource_id) REFERENCES public.resource_access_line(id, resource_id),
    UNIQUE (line_id, version),
    UNIQUE (id, resource_id),
    CHECK ((origin_row_id IS NULL) = (origin_row_version IS NULL)),
    CHECK ((legacy_formal_config_id IS NULL) = (legacy_formal_config_revision IS NULL)),
    CHECK (num_nonnulls(sealed_api_key, origin_row_id, legacy_formal_config_id) > 0),
    CHECK (sealed_api_key IS NULL OR (origin_row_id IS NULL AND legacy_formal_config_id IS NULL))
);

COMMENT ON COLUMN public.resource_access_line_version.sealed_api_key IS
    'Ciphertext for newly entered credentials. Imported versions retain their source references instead of copying legacy keys.';

ALTER TABLE public.test_job ADD COLUMN IF NOT EXISTS access_line_version_id bigint;

-- The composite foreign key verifies that the selected version belongs to the tested resource.
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conrelid = 'public.test_job'::regclass
          AND conname = 'fk_test_job_access_line_resource'
    ) THEN
        ALTER TABLE public.test_job ADD CONSTRAINT fk_test_job_access_line_resource
            FOREIGN KEY (access_line_version_id, resource_id)
            REFERENCES public.resource_access_line_version(id, resource_id);
    END IF;
END;
$$;

CREATE INDEX IF NOT EXISTS idx_test_job_access_line_version
    ON public.test_job(access_line_version_id) WHERE access_line_version_id IS NOT NULL;

INSERT INTO public.resource_access_line_version (
    line_id, resource_id, version, supplier_model_id, base_url, protocols, sealed_api_key, origin_row_id, origin_row_version,
    legacy_formal_config_id, legacy_formal_config_revision
)
SELECT id, resource_id, 1, supplier_model_id, base_url, protocols, sealed_api_key, origin_row_id, origin_row_version,
    legacy_formal_config_id, legacy_formal_config_revision
FROM public.resource_access_line;

UPDATE public.test_job j SET access_line_version_id = v.id
FROM public.resource_access_line_version v WHERE v.line_id = j.access_line_id;

CREATE OR REPLACE FUNCTION public.initialize_approved_resource_access_line(
    p_resource_id bigint, p_row_id bigint, p_row_version bigint
) RETURNS void LANGUAGE plpgsql AS $$
DECLARE
    source_row public.submission_row_with_config%ROWTYPE;
    access_line_id bigint;
    access_version_id bigint;
BEGIN
    SELECT sr.* INTO source_row
    FROM public.submission_row_with_config sr
    JOIN public.submission s ON s.id = sr.submission_id
    JOIN public.resource r ON r.id = sr.resource_id AND r.supplier_id = s.supplier_id
        AND r.standard_model_id = sr.standard_model_id AND r.region = s.region
    WHERE sr.id = p_row_id AND r.id = p_resource_id AND p_row_version > 0
        AND s.kind = 'MODEL_NEW' AND s.status IN ('PROCESSING', 'COMPLETED')
        AND sr.decision = 'APPROVED' AND sr.row_status NOT IN ('CANCELED', 'REJECTED')
        AND btrim(sr.supplier_model_name) <> '' AND btrim(sr.test_base_url) <> ''
        AND (btrim(sr.test_api_key_enc) <> '' OR lower(btrim(sr.test_base_url)) = 'demo');
    IF NOT FOUND THEN
        RETURN;
    END IF;

    INSERT INTO public.resource_access_line (resource_id, name, initial_source)
    VALUES (p_resource_id, '接入信息 1', 'APPROVAL')
    ON CONFLICT (resource_id, initial_source) DO NOTHING
    RETURNING id INTO access_line_id;
    IF NOT FOUND THEN
        RETURN;
    END IF;

    INSERT INTO public.resource_access_line_version (
        line_id, resource_id, version, supplier_model_id, base_url,
        protocols, origin_row_id, origin_row_version
    ) VALUES (
        access_line_id, p_resource_id, 1, source_row.supplier_model_name, btrim(source_row.test_base_url),
        source_row.protocols, source_row.id, p_row_version
    ) RETURNING id INTO access_version_id;

    -- Associate only known jobs on this row whose saved target agrees with its proof.
    UPDATE public.test_job j
    SET access_line_version_id = access_version_id
    WHERE j.resource_id = p_resource_id AND j.access_line_version_id IS NULL
        AND j.request_payload->>'source' IN ('SUPPLIER', 'INTERNAL')
        AND j.request_payload->>'model' = source_row.supplier_model_name
        AND j.request_payload->>'base_url' = btrim(source_row.test_base_url)
        AND NULLIF(j.target_fingerprint, '') IS NOT NULL
        AND (
            (j.id = source_row.test_job_id AND j.category <> 'stress'
                AND j.target_fingerprint IN (source_row.test_fingerprint, source_row.connectivity_fingerprint))
            OR (j.id = source_row.stress_job_id AND j.category = 'stress'
                AND j.target_fingerprint = source_row.stress_fingerprint)
        );
END;
$$;

ALTER TABLE public.test_job DROP COLUMN access_line_test_current, DROP COLUMN access_line_id;
ALTER TABLE public.resource_access_line
    DROP COLUMN supplier_model_id,
    DROP COLUMN base_url,
    DROP COLUMN protocols,
    DROP COLUMN sealed_api_key,
    DROP COLUMN origin_row_id,
    DROP COLUMN origin_row_version,
    DROP COLUMN legacy_formal_config_id,
    DROP COLUMN legacy_formal_config_revision;
