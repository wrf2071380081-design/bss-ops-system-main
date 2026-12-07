-- 000101: 客户报价「导出即定稿」标记
--
-- 背景：原型 Token-Ops v0.2.3 的报价编辑器只有「保存草稿 / 查看草稿 / 导出正式报价」，
-- 导出即定稿（提示语：报价单已导出并保存本次历史版本），没有提交审批、没有通过/驳回。
-- 本次改造把「报价审批」从主流程摘掉，客户「接入模型」的可开通候选改为从
-- **已导出的报价单**里取，因此需要一个「导出过」的落地点：exported_at。
--
-- 为什么加列而不是复用 status：
--   status 表达的是审批状态（DRAFT/PENDING/APPROVED…），去掉审批后它对"是否定稿"没有语义；
--   而界面要显示「最后导出时间」（原型历史报价表），本来就必须有时间戳。
--
-- 存量回填：旧流程里「审批通过」的报价单就是当年可对外使用的那一版，视同已定稿，
-- 用 updated_at（= 审批通过时间）回填，保证改造前后「接入模型」候选数量不变。
ALTER TABLE customer_quote ADD COLUMN IF NOT EXISTS exported_at timestamptz;
ALTER TABLE customer_quote ADD COLUMN IF NOT EXISTS exported_by bigint;

UPDATE customer_quote
   SET exported_at = updated_at
 WHERE exported_at IS NULL
   AND status IN ('APPROVED', 'PARTIAL');
