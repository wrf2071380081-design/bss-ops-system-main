-- 000104：放宽 contract / credit_line 的 file_id 校验（2026-12-09）
--
-- 背景：5d62ed7 把合同附件引用从「不透明 f12 前缀」改成可读的 path 式 key
-- （contracts/YYYY/MM/<32hex>.<ext>），后端与前端都跟着改了，
-- 但 000044 建的两条 CHECK 还在校验旧格式 —— 上传成功后建合同记录必失败（500）。
--
-- 本迁移**只改 file_id 的正则**；constraint 的其它条件（contract_key / version /
-- subject_type / document_name / document_no / reason / created_by / amount /
-- currency / direction）一字不动，逐条照抄 000044 的定义。
--
-- 顺序很重要：先 DROP 旧约束 → 把历史引用改写成新格式 → 再 ADD 新约束。
-- 反过来做的话，UPDATE 会被旧约束挡住（"new row violates check constraint"）。
--
-- 新正则与 supplyfiles/f12_attachment_key.go 的 f12AttachmentRefPattern 对齐：
--   ^contracts/[0-9]{4}/[0-9]{2}/[a-f0-9]{32}(\.[a-z0-9]{1,8})?$
-- 扩展名白名单不写进正则（后端已校验；后端白名单变化时数据库不必再改一次）。

ALTER TABLE public.contract DROP CONSTRAINT IF EXISTS ck_contract_f12_record;
ALTER TABLE public.credit_line DROP CONSTRAINT IF EXISTS ck_credit_line_f12_record;

-- 历史引用归一
--
-- 库里还留着旧格式的附件引用。它们指向的对象在新命名规则下已经读不到
-- （5d62ed7 之后下载一律 404），但字符串会让新 CHECK 建不上。
-- 这里把字符串改写成新格式（年/月用 1970/01 标记历史、不带扩展名）：
-- **只改路径字符串，不伪造文件、不删业务字段**（合同号、文件名、经办人全部保留）。
UPDATE public.contract
   SET file_id = replace(file_id, 'f12:v1:', 'contracts/1970/01/')
 WHERE file_id ~ '^f12:v1:[a-f0-9]{32}$';

UPDATE public.credit_line
   SET file_id = replace(file_id, 'f12:v1:', 'contracts/1970/01/')
 WHERE file_id ~ '^f12:v1:[a-f0-9]{32}$';

ALTER TABLE public.contract ADD CONSTRAINT ck_contract_f12_record CHECK (
  contract_key IS NULL OR (
    contract_key ~ '^[1-9][0-9]{0,18}$' AND version > 0
    AND subject_type IN ('SUPPLIER','CUSTOMER')
    AND coalesce(btrim(document_name),'') <> ''
    AND coalesce(btrim(document_no),'') <> ''
    AND coalesce(file_id,'') ~ '^contracts/[0-9]{4}/[0-9]{2}/[a-f0-9]{32}(\.[a-z0-9]{1,8})?$'
    AND coalesce(btrim(reason),'') <> '' AND created_by IS NOT NULL
  )
);

ALTER TABLE public.credit_line ADD CONSTRAINT ck_credit_line_f12_record CHECK (
  document_name IS NULL OR (
    coalesce(btrim(document_name),'') <> ''
    AND coalesce(btrim(document_no),'') <> ''
    AND coalesce(file_id,'') ~ '^contracts/[0-9]{4}/[0-9]{2}/[a-f0-9]{32}(\.[a-z0-9]{1,8})?$'
    AND coalesce(btrim(reason),'') <> '' AND created_by IS NOT NULL
    AND version > 0 AND amount > 0 AND currency ~ '^[A-Z]{3}$'
    AND ((subject_type='SUPPLIER' AND direction='SUPPLIER_TO_US')
      OR (subject_type='CUSTOMER' AND direction='US_TO_CUSTOMER'))
  )
);
