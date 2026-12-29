ALTER TABLE public.submission
  DROP COLUMN IF EXISTS public_rejection_reason,
  DROP COLUMN IF EXISTS internal_handling_note;
