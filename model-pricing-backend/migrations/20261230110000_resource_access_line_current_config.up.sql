ALTER TABLE public.resource_access_line
    ADD COLUMN supplier_model_id varchar(128) CHECK (btrim(supplier_model_id) <> ''),
    ADD COLUMN base_url text CHECK (btrim(base_url) <> ''),
    ADD COLUMN protocols jsonb CHECK (protocols IS NULL OR jsonb_typeof(protocols) = 'array'),
    ADD COLUMN sealed_api_key text CHECK (sealed_api_key IS NULL OR btrim(sealed_api_key) <> ''),
    ADD COLUMN origin_row_id bigint REFERENCES public.submission_row_with_config(id),
    ADD COLUMN origin_row_version bigint CHECK (origin_row_version > 0),
    ADD COLUMN legacy_formal_config_id bigint REFERENCES public.supplier_formal_config(id),
    ADD COLUMN legacy_formal_config_revision bigint CHECK (legacy_formal_config_revision > 0);

WITH latest AS (
    SELECT DISTINCT ON (line_id) *
    FROM public.resource_access_line_version
    ORDER BY line_id, version DESC
)
UPDATE public.resource_access_line l
SET (supplier_model_id, base_url, protocols, sealed_api_key, origin_row_id, origin_row_version,
    legacy_formal_config_id, legacy_formal_config_revision) =
    (v.supplier_model_id, v.base_url, v.protocols, v.sealed_api_key, v.origin_row_id, v.origin_row_version, v.legacy_formal_config_id, v.legacy_formal_config_revision)
FROM latest v WHERE v.line_id = l.id;

ALTER TABLE public.resource_access_line
    ALTER COLUMN supplier_model_id SET NOT NULL,
    ALTER COLUMN base_url SET NOT NULL,
    ADD CHECK ((origin_row_id IS NULL) = (origin_row_version IS NULL)),
    ADD CHECK ((legacy_formal_config_id IS NULL) = (legacy_formal_config_revision IS NULL)),
    ADD CHECK (num_nonnulls(sealed_api_key, origin_row_id, legacy_formal_config_id) > 0),
    ADD CHECK (sealed_api_key IS NULL OR (origin_row_id IS NULL AND legacy_formal_config_id IS NULL));

ALTER TABLE public.test_job
    ADD COLUMN access_line_id bigint,
    ADD COLUMN access_line_test_current boolean NOT NULL DEFAULT false,
    ADD CONSTRAINT fk_test_job_saved_access_line_resource
        FOREIGN KEY (access_line_id, resource_id) REFERENCES public.resource_access_line(id, resource_id),
    ADD CHECK (NOT access_line_test_current OR access_line_id IS NOT NULL);

WITH latest AS (
    SELECT line_id, max(version) AS version FROM public.resource_access_line_version GROUP BY line_id
)
UPDATE public.test_job j
SET access_line_id = v.line_id, access_line_test_current = (latest.version = v.version)
FROM public.resource_access_line_version v JOIN latest USING (line_id)
WHERE j.access_line_version_id = v.id;

CREATE INDEX idx_test_job_access_line ON public.test_job (access_line_id)
    WHERE access_line_id IS NOT NULL;

CREATE OR REPLACE FUNCTION public.initialize_approved_resource_access_line(
    p_resource_id bigint, p_row_id bigint, p_row_version bigint
) RETURNS void LANGUAGE plpgsql AS $$
DECLARE
    source_row public.submission_row_with_config%ROWTYPE;
    new_line_id bigint;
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

    INSERT INTO public.resource_access_line (
        resource_id, name, initial_source, supplier_model_id, base_url,
        protocols, origin_row_id, origin_row_version
    ) VALUES (
        p_resource_id, '接入信息 1', 'APPROVAL', source_row.supplier_model_name,
        btrim(source_row.test_base_url), source_row.protocols, source_row.id, p_row_version
    )
    ON CONFLICT (resource_id, initial_source) DO NOTHING
    RETURNING id INTO new_line_id;
    IF NOT FOUND THEN
        RETURN;
    END IF;

    -- Associate only known jobs on this row whose saved target agrees with its proof.
    UPDATE public.test_job j
    SET access_line_id = new_line_id, access_line_test_current = true
    WHERE j.resource_id = p_resource_id AND j.access_line_id IS NULL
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

ALTER TABLE public.test_job DROP COLUMN access_line_version_id;
DROP TABLE public.resource_access_line_version;
