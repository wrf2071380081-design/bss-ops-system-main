-- 需求 08：客户接入模型列表（排序/待开通行取数与人工补录标记）。
--
-- 三件事，都有明确理由：
--
-- ① 列表按 (customer_profile_id, state) 查未归档绑定 → 加部分索引。
--    原来只有按模型聚合的全表扫，客户多了以后这个页面会先慢下来。
--
-- ② manual_entry：手工补录标记。
--    产品文档与原型全文 0 次「补录」——POST /resource-links 不是产品功能，
--    它是「开通流程内部调用 + 手工补录」的双用途接口。本需求把它收紧到 M8:A，
--    并要求经它建出来的 ACTIVE 绑定在列表上能看出「这是人工补的，不是走流程办的」。
--    用列而不是靠审计反查：列表每行都查一次 operation_log 太贵，
--    而且审计 action 名一旦改动，历史行就认不出来了。
ALTER TABLE public.customer_resource_link
  ADD COLUMN IF NOT EXISTS manual_entry boolean NOT NULL DEFAULT false;

COMMENT ON COLUMN public.customer_resource_link.manual_entry IS
  '是否人工补录（POST /resource-links 建的绑定）：true=绕过开通流程手工登记；'
  'false=由开通流程/供应域联动产生。仅用于展示与审计区分，不参与任何状态判定。';

CREATE INDEX IF NOT EXISTS idx_crl_customer_state
  ON public.customer_resource_link(customer_profile_id, state)
  WHERE archived = FALSE;
