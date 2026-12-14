-- 回滚：恢复普通唯一索引（注意：若库中已有多个空手机号，本语句会失败，需先补齐数据）
DROP INDEX IF EXISTS uk_staff_mobile;
CREATE UNIQUE INDEX uk_staff_mobile ON internal_staff(mobile);
