-- 000110 回滚：恢复 role.data_scope 列（默认 ALL，与删除前的赋值一致）。
-- 注意：代码已经不再读它，回滚列不会恢复任何行级过滤行为。
ALTER TABLE role ADD COLUMN IF NOT EXISTS data_scope varchar(16) NOT NULL DEFAULT 'ALL';
