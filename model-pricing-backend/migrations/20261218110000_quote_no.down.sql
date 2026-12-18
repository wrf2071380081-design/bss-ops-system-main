-- 回滚需求 07 的单号与索引变更。
--
-- ⚠️ 有损：多张正式单回滚后会违反 uk_cq_formal（每客户一张），
-- 所以 down 只重建索引结构，不替你删数据——真回滚前必须先人工清理/
-- 把多余的单改成 DRAFT，否则 SET/CREATE INDEX 会失败（这比静默删数据安全）。
--
-- 顺序：先建回旧索引（可能在有重复数据时失败，失败说明必须先清数据）→ 再删列。
-- version_no 在新模型下都是 1，回滚后 uk_cq_ver 会立刻冲突，故 rebuild 时
-- 按「同客户行号」临时改回连续编号，保证索引能建起来。

-- ① 先恢复 uk_cq_ver：把同一客户的行按 id 顺序重新编号 1..n
WITH numbered AS (
  SELECT id, row_number() OVER (PARTITION BY customer_id ORDER BY id) AS seq
    FROM public.customer_quote
)
UPDATE public.customer_quote q
   SET version_no = n.seq
  FROM numbered n
 WHERE q.id = n.id;

-- 按 000005 的原始形态建回**表约束**（不是独立索引），保持与基线一致。
ALTER TABLE public.customer_quote
  DROP CONSTRAINT IF EXISTS uk_cq_ver;
ALTER TABLE public.customer_quote
  ADD CONSTRAINT uk_cq_ver UNIQUE (customer_id, version_no);

-- ② 恢复 uk_cq_formal：只在该客户确实只有一张 FORMAL 时才能建成功
CREATE UNIQUE INDEX IF NOT EXISTS uk_cq_formal
  ON public.customer_quote(customer_id)
  WHERE status = 'FORMAL';

-- ③ 删掉新加的索引与列
DROP INDEX IF EXISTS public.uk_cq_no;

ALTER TABLE public.customer_quote DROP COLUMN IF EXISTS quote_no;
ALTER TABLE public.customer_quote DROP COLUMN IF EXISTS exported_snapshot;
