DO $$
BEGIN
  LOCK TABLE public.customer_profile IN ACCESS EXCLUSIVE MODE;

  IF EXISTS (
    SELECT 1
    FROM pg_attribute
    WHERE attrelid = 'public.customer_profile'::regclass
      AND attname = 'registration_country'
      AND NOT attisdropped
  ) THEN
    IF EXISTS (SELECT 1 FROM public.customer_profile WHERE registration_country IS NOT NULL) THEN
      RAISE EXCEPTION 'Cannot drop customer registration country while recorded values exist';
    END IF;

    ALTER TABLE public.customer_profile
      DROP COLUMN IF EXISTS registration_country;
  END IF;
END;
$$;
