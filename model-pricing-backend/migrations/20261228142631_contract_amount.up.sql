ALTER TABLE public.contract ADD COLUMN IF NOT EXISTS amount numeric(20,2) CHECK (amount >= 0);
COMMENT ON COLUMN public.contract.amount IS 'Documented contract amount in settlement_currency, independent of credit_line';
