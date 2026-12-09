-- 回滚：把 file_id 正则改回旧格式（f12 前缀 + 32 hex）。
--
-- 顺序同样是先 DROP 再改数据再 ADD（否则 UPDATE 会被当前约束挡住）。
-- 只把本迁移归一过的 1970/01 历史引用改回旧格式，不动真正的新写入文件。
--
-- 注意：如果库里已有真实新格式（contracts/YYYY/MM/...）的记录，ADD CONSTRAINT
-- 仍会因校验既有行失败 —— 这是预期的：数据已经用上新格式，不该盲目回退。

ALTER TABLE public.contract DROP CONSTRAINT IF EXISTS ck_contract_f12_record;
ALTER TABLE public.credit_line DROP CONSTRAINT IF EXISTS ck_credit_line_f12_record;

UPDATE public.contract
   SET file_id = replace(file_id, 'contracts/1970/01/', 'f12:v1:')
 WHERE file_id ~ '^contracts/1970/01/[a-f0-9]{32}$';

UPDATE public.credit_line
   SET file_id = replace(file_id, 'contracts/1970/01/', 'f12:v1:')
 WHERE file_id ~ '^contracts/1970/01/[a-f0-9]{32}$';

ALTER TABLE public.contract ADD CONSTRAINT ck_contract_f12_record CHECK (
  contract_key IS NULL OR (
    contract_key ~ '^[1-9][0-9]{0,18}$' AND version > 0
    AND subject_type IN ('SUPPLIER','CUSTOMER')
    AND coalesce(btrim(document_name),'') <> ''
    AND coalesce(btrim(document_no),'') <> ''
    AND coalesce(file_id,'') ~ '^f12:v1:[a-f0-9]{32}$'
    AND coalesce(btrim(reason),'') <> '' AND created_by IS NOT NULL
  )
);

ALTER TABLE public.credit_line ADD CONSTRAINT ck_credit_line_f12_record CHECK (
  document_name IS NULL OR (
    coalesce(btrim(document_name),'') <> ''
    AND coalesce(btrim(document_no),'') <> ''
    AND coalesce(file_id,'') ~ '^f12:v1:[a-f0-9]{32}$'
    AND coalesce(btrim(reason),'') <> '' AND created_by IS NOT NULL
    AND version > 0 AND amount > 0 AND currency ~ '^[A-Z]{3}$'
    AND ((subject_type='SUPPLIER' AND direction='SUPPLIER_TO_US')
      OR (subject_type='CUSTOMER' AND direction='US_TO_CUSTOMER'))
  )
);
