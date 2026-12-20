-- 回滚需求 06 的两个列。有损：AMOUNT 行会丢掉用户填的原始金额。
ALTER TABLE public.customer_quote_item DROP COLUMN IF EXISTS amount_input;
ALTER TABLE public.customer_quote_item DROP COLUMN IF EXISTS pricing_mode;
