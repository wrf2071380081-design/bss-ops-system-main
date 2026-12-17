-- 需求 11：客户「商机 → 合作」阶段（established）
--
-- 背景：合作阶段此前是**算出来的**（有生效报价 / 有开通绑定 / 有未完成报价 → 合作），
-- 结果「只在报价、还没开通」的客户也显示合作。阶段应当是**事实**，不是推测：
-- 首次正式开通时置真，之后停用也不回退。所以加这一列，并改判定（customer_workspace.go）。

ALTER TABLE public.customer_profile
  ADD COLUMN IF NOT EXISTS established boolean NOT NULL DEFAULT true;

COMMENT ON COLUMN public.customer_profile.established IS
  '是否已转合作：false=商机（仅建档，未开通）；true=合作（首次正式开通后置真；停用不回退）';

-- 默认 true 是刻意的：迁移前所有客户都按「有报价/有绑定即合作」显示，
-- 若默认 false，存量客户会集体掉回「商机」。生产无真实客户，但这条不影响回滚语义。

-- 注册地区可空（设计 §4.2 ⑤「region 可空；填了只存原值，不推断分类」）。
-- region 是需求 10 的「唯一权威」，所以「不知道」只能用 NULL 表达——
-- 用 'CN' 兜底等于替用户推断，界面会把「未记录」显示成「国内」。
ALTER TABLE public.customer_profile ALTER COLUMN region DROP NOT NULL;

COMMENT ON COLUMN public.customer_profile.region IS
  '注册地区（CN/OVERSEAS；NULL=未记录）。需求 10 起主体分类与结算币种由它派生';
