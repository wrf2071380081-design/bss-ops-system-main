-- 000109 回滚：去掉报价单上的两个办理人列。
ALTER TABLE quote_sheet
  DROP COLUMN IF EXISTS tech_assignee_id,
  DROP COLUMN IF EXISTS business_assignee_id;
