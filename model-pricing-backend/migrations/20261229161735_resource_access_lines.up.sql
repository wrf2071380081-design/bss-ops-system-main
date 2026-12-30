CREATE TABLE IF NOT EXISTS public.resource_access_line (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    resource_id bigint NOT NULL REFERENCES public.resource(id),
    name varchar(128) NOT NULL CHECK (btrim(name) <> ''),
    revision bigint NOT NULL DEFAULT 1 CHECK (revision > 0),
    initial_source varchar(16) CHECK (initial_source IN ('APPROVAL', 'LEGACY_FORMAL')),
    formal_registered boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    deleted_at timestamptz,
    UNIQUE (id, resource_id),
    UNIQUE (resource_id, initial_source),
    CHECK (deleted_at IS NULL OR NOT formal_registered)
);

CREATE INDEX IF NOT EXISTS idx_resource_access_line_resource
    ON public.resource_access_line (resource_id, id) WHERE deleted_at IS NULL;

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
COMMENT ON COLUMN public.resource_access_line.formal_registered IS
    'A formal binding is registered for this line. The resource state separately determines whether it is supplying.';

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

-- The resource control snapshot pins the approved row and the approved submission revision.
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

-- The approval audit is written at the end of the existing approval transaction,
-- after both the resource control record and the approved row link exist.
CREATE OR REPLACE FUNCTION public.initialize_access_lines_on_approval()
RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM public.initialize_approved_resource_access_line(
        sr.resource_id, sr.id, (NEW."after"->>'source_revision')::bigint
    )
    FROM jsonb_array_elements(NEW."after"->'rows') AS approved(item)
    JOIN public.submission_row_with_config sr
      ON sr.id::text = approved.item->>'id'
     AND sr.resource_id::text = approved.item->>'resource_id'
    WHERE sr.submission_id = NEW.entity_id;
    RETURN NEW;
END;
$$;

DROP TRIGGER IF EXISTS initialize_access_lines_on_approval ON public.operation_log;
CREATE TRIGGER initialize_access_lines_on_approval AFTER INSERT ON public.operation_log
FOR EACH ROW WHEN (
    NEW.entity_type = 'submission' AND NEW.action = 'APPROVE'
    AND NEW."after"->>'contract' = 'supply.handling_approval'
    AND NEW."after"->>'kind' = 'MODEL_NEW'
) EXECUTE FUNCTION public.initialize_access_lines_on_approval();

DO $$
DECLARE
    binding record;
    matched_line_id bigint;
BEGIN
    FOR binding IN
        SELECT r.id AS resource_id, sr.id AS row_id, sr.test_api_key_enc AS row_key,
            head.data->>'origin_row_version' AS row_version,
            c.id AS config_id, c.revision AS config_revision, c.base_url, c.api_key_enc,
            head.data->>'supplier_model_id' AS model_id
        FROM public.resource r
        JOIN LATERAL (
            SELECT l."after"->'resource' AS data, l."after"->>'contract' AS contract
            FROM public.operation_log l
            WHERE l.entity_type = 'resource' AND l.entity_id = r.id AND l.action = 'RESOURCE_REVISION'
            ORDER BY l.id DESC LIMIT 1
        ) head ON head.contract = 'supply.resource' AND head.data->>'id' = r.id::text
        LEFT JOIN public.submission_row_with_config sr
          ON sr.id::text = head.data->>'origin_row_id' AND sr.resource_id = r.id
        LEFT JOIN public.supplier_formal_config c
          ON r.ever_admitted AND c.id::text = head.data->>'formal_config_id'
         AND c.revision::text = head.data->>'formal_config_revision' AND c.status = 'ACTIVE'
         AND c.confirmed_revision = c.revision AND c.supplier_id = r.supplier_id AND c.region = r.region
         AND btrim(c.base_url) <> '' AND btrim(c.api_key_enc) <> ''
         AND head.data->>'supplier_model_id' = r.supplier_model_name
    LOOP
        IF binding.row_id IS NOT NULL AND binding.row_version ~ '^[1-9][0-9]*$' THEN
            PERFORM public.initialize_approved_resource_access_line(
                binding.resource_id, binding.row_id, binding.row_version::bigint
            );
        END IF;
        IF binding.config_id IS NULL THEN
            CONTINUE;
        END IF;

        -- Reuse the original line only when the two sources identify the same target.
        UPDATE public.resource_access_line_version v
        SET legacy_formal_config_id = binding.config_id,
            legacy_formal_config_revision = binding.config_revision
        FROM public.resource_access_line l
        WHERE l.id = v.line_id AND l.resource_id = binding.resource_id
            AND l.initial_source = 'APPROVAL' AND l.deleted_at IS NULL
            AND v.version = 1 AND v.origin_row_id = binding.row_id
            AND v.supplier_model_id = binding.model_id AND v.base_url = btrim(binding.base_url)
            AND binding.row_key = binding.api_key_enc
            AND v.legacy_formal_config_id IS NULL
        RETURNING l.id INTO matched_line_id;
        IF FOUND THEN
            UPDATE public.resource_access_line SET formal_registered = true WHERE id = matched_line_id;
            CONTINUE;
        END IF;

        -- A different verified production configuration belongs to a separate line.
        WITH inserted AS (
            INSERT INTO public.resource_access_line (resource_id, name, initial_source, formal_registered)
            SELECT binding.resource_id, '原正式供货', 'LEGACY_FORMAL', true
            WHERE NOT EXISTS (
                SELECT 1 FROM public.resource_access_line_version v
                WHERE v.resource_id = binding.resource_id AND v.legacy_formal_config_id = binding.config_id
                  AND v.legacy_formal_config_revision = binding.config_revision
            )
            ON CONFLICT (resource_id, initial_source) DO NOTHING
            RETURNING id
        )
        INSERT INTO public.resource_access_line_version (
            line_id, resource_id, version, supplier_model_id, base_url,
            legacy_formal_config_id, legacy_formal_config_revision
        )
        SELECT id, binding.resource_id, 1, binding.model_id, btrim(binding.base_url),
            binding.config_id, binding.config_revision
        FROM inserted;
    END LOOP;
END;
$$;
