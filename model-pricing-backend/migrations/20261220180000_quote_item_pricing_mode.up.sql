-- 需求 06：报价行内计费方式。
--
-- 两种方式并存，逐行独立：
--   COEFFICIENT = 原倍率报价（沿用既有「毛利率→系数」的 6 位口径）
--   AMOUNT      = 基准金额报价（填销售金额，反算出 3 位系数）
--
-- 为什么存 amount_input：金额模式下反算出的系数已经取整，继续编辑时若从系数反推金额
-- 会对不上用户当初填的数（0.834 反推 1.0008，而不是 1）。必须留原值。
ALTER TABLE public.customer_quote_item
  ADD COLUMN IF NOT EXISTS pricing_mode varchar(16) NOT NULL DEFAULT 'COEFFICIENT',
  ADD COLUMN IF NOT EXISTS amount_input numeric(20,6) NULL;

COMMENT ON COLUMN public.customer_quote_item.pricing_mode IS
  'COEFFICIENT=原倍率报价；AMOUNT=基准金额报价（需求 06）';
COMMENT ON COLUMN public.customer_quote_item.amount_input IS
  '金额模式下用户填的销售金额原值（便于继续编辑回填）；系数模式为 NULL';

-- 历史数据：全部视为系数模式（列有 DEFAULT，这里显式再兜一次，
-- 防止某些库的 ADD COLUMN 走的是 no-rewrite 路径把老行留成 NULL）。
UPDATE public.customer_quote_item
   SET pricing_mode = 'COEFFICIENT'
 WHERE pricing_mode IS NULL;

-- 不加 CHECK 约束：pricing_mode 与 amount_input 的一致性由应用层保证
-- （DB 约束写起来复杂、收益低，设计 §3.1 已定）。
