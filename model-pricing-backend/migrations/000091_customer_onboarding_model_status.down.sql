ALTER TABLE customer_onboarding_model DROP CONSTRAINT IF EXISTS ck_cobm_status;
ALTER TABLE customer_onboarding_model DROP COLUMN IF EXISTS cancel_reason;
ALTER TABLE customer_onboarding_model DROP COLUMN IF EXISTS status;
