ALTER TABLE model_catalog.capture_vendors
    ADD COLUMN IF NOT EXISTS enabled boolean NOT NULL DEFAULT true,
    ADD COLUMN IF NOT EXISTS onboarding jsonb;
