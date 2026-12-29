DO $$
BEGIN
  LOCK TABLE public.contract IN ACCESS EXCLUSIVE MODE;
  IF EXISTS (
    SELECT 1 FROM pg_attribute
    WHERE attrelid = 'public.contract'::regclass AND attname = 'amount' AND NOT attisdropped
  ) THEN
    IF EXISTS (SELECT 1 FROM public.contract WHERE amount IS NOT NULL) THEN
      RAISE EXCEPTION 'Cannot drop contract amounts while recorded values exist';
    END IF;
    ALTER TABLE public.contract DROP COLUMN IF EXISTS amount;
  END IF;
END;
$$;
