ALTER TABLE public.submission
  ADD COLUMN IF NOT EXISTS internal_handling_note text,
  ADD COLUMN IF NOT EXISTS public_rejection_reason text;
