-- 回滚 000089：只撤约束，不回写数据（PENDING_ADMIT 已是废弃值，回写没有意义）。

ALTER TABLE resource DROP CONSTRAINT IF EXISTS ck_resource_state;
