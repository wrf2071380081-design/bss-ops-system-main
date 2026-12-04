ALTER TABLE customer_profile DROP CONSTRAINT IF EXISTS ck_customer_first_region;
ALTER TABLE customer_profile DROP COLUMN IF EXISTS first_region;
