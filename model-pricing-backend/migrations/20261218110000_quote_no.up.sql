-- 需求 07：独立正式报价单（单号 + 定稿快照），并去掉两个不再成立的唯一索引。
--
-- 语义变化：以前「同客户同编号多版本」（uk_cq_ver 保证 v1/v2 不重复），
-- 现在「每次正式导出生成独立单号、内容不可变」，所以 version_no 不再承载唯一性，
-- 而 uk_cq_formal（每客户只能一张正式单）与需求直接冲突。两个一起删。

-- ① 定稿快照：导出那一刻冻结展示内容，重下不查当前数据。
ALTER TABLE public.customer_quote ADD COLUMN IF NOT EXISTS exported_snapshot jsonb;

COMMENT ON COLUMN public.customer_quote.exported_snapshot IS
  '导出定稿快照：客户名、我方公司、模型行、计费明细、导出人与时间。下载只读这里，'
  '保证改名/改价后重下内容不变。与 snapshot（商务属性留痕）是两回事，不要混用。';

-- ② 对外单号。草稿没有单号（NULL），导出成单时分配。
ALTER TABLE public.customer_quote ADD COLUMN IF NOT EXISTS quote_no text;

COMMENT ON COLUMN public.customer_quote.quote_no IS
  '对外报价单号，正式导出时生成（CQ-YYYYMMDD-NNNN）；草稿为空';

-- ③ 回填历史：每条老行给一个独立单号，不合并历史版本。
--    用 id 补位而不是按当日序号：迁移是一次性动作，id 天然唯一，
--    不会因为同日行数多而撞号（lpad 只保证至少 4 位，超出照常显示）。
UPDATE public.customer_quote
   SET quote_no = 'CQ-' || to_char(created_at AT TIME ZONE 'Asia/Shanghai', 'YYYYMMDD')
                  || '-' || lpad(id::text, 4, '0')
 WHERE quote_no IS NULL;

-- ④ 单号唯一（允许空：草稿不占号）。这是删掉 uk_cq_ver 之后的**新并发兜底**：
--    并发生成同一单号 → 23505 → 上层转 409 让用户重试。
CREATE UNIQUE INDEX IF NOT EXISTS uk_cq_no
  ON public.customer_quote(quote_no)
  WHERE quote_no IS NOT NULL AND quote_no <> '';

-- ⑤ 去掉「每客户只能一张正式单」。
DROP INDEX IF EXISTS public.uk_cq_formal;

-- ⑥ 去掉「同客户同版本号唯一」：新模型下 version_no 固定为 1，
--    再留着它反而会挡住「同客户多张草稿/多张正式单」。
--
--    ⚠️ uk_cq_ver 在 000005 里是以**表约束**（CONSTRAINT … UNIQUE）建的，
--    不是独立索引，所以 DROP INDEX 会报「constraint requires it」。
--    必须先 DROP CONSTRAINT；后面那句 DROP INDEX 只是给「有人手动改成了索引」的库兜底。
ALTER TABLE public.customer_quote DROP CONSTRAINT IF EXISTS uk_cq_ver;
DROP INDEX IF EXISTS public.uk_cq_ver;

COMMENT ON COLUMN public.customer_quote.version_no IS
  '【历史】0.3.3 之前用于同编号多版本；现在固定为 1，仅历史单展示用，不再参与唯一性';
