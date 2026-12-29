DO $$
BEGIN
  ALTER TABLE public.customer_profile
    ADD COLUMN IF NOT EXISTS registration_country varchar(2);

  IF NOT EXISTS (
    SELECT 1
    FROM pg_constraint
    WHERE conrelid = 'public.customer_profile'::regclass
      AND conname = 'ck_customer_profile_registration_country'
  ) THEN
    ALTER TABLE public.customer_profile
      ADD CONSTRAINT ck_customer_profile_registration_country
      CHECK (registration_country IS NULL OR registration_country ~ '^[A-Z]{2}$');
  END IF;

  COMMENT ON COLUMN public.customer_profile.registration_country IS
    'ISO 3166-1 alpha-2 registration country or territory; NULL when unrecorded';
END;
$$;
