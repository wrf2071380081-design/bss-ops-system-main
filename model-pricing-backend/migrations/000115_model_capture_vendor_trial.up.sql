ALTER TABLE model_catalog.capture_vendors
    ADD COLUMN enabled boolean NOT NULL DEFAULT true,
    ADD COLUMN onboarding jsonb;
