-- 回滚需求 11 的 customer_profile 变更。
--
-- ⚠️ 本回滚是**有损**的：
--   1. region 原本用 NULL 表达「未记录」，恢复 NOT NULL 前必须回填，
--      回填值只能是 'CN'（CHECK 只允许 CN/OVERSEAS）——等于把「未记录」写成「国内」。
--   2. established 整列删除，「合作/商机」的事实随之丢失。
--
-- 只在确认要放弃「商机可以没有注册地区」这个能力时才执行。

UPDATE public.customer_profile SET region = 'CN' WHERE region IS NULL;

ALTER TABLE public.customer_profile ALTER COLUMN region SET NOT NULL;

COMMENT ON COLUMN public.customer_profile.region IS '注册地区（CN/OVERSEAS）';

ALTER TABLE public.customer_profile DROP COLUMN IF EXISTS established;
