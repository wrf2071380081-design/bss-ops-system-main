-- 000089: 收敛资源状态字典，PENDING_ADMIT → PENDING_ACCESS
--
-- 背景：resource_state_store 写入时把 PENDING_ACCESS 改名为 PENDING_ADMIT 存库，
-- 但读取时没有反向转换；领域层（domain/supply/resource.go）的合法状态集合是
-- PENDING_TEST / PENDING_ACCESS / ADMITTED / OFFLINE，不认 PENDING_ADMIT，
-- 于是绑定正式配置、登记接入等动作一律判非法 → 409。
--
-- 状态字典只保留 PENDING_ACCESS 一个值（对应原型的「待接入」）。

UPDATE resource SET state = 'PENDING_ACCESS' WHERE state = 'PENDING_ADMIT';

-- 数据完整性：仍然只允许四个状态。
ALTER TABLE resource DROP CONSTRAINT IF EXISTS ck_resource_state;
ALTER TABLE resource ADD CONSTRAINT ck_resource_state
  CHECK (state IN ('PENDING_TEST', 'PENDING_ACCESS', 'ADMITTED', 'OFFLINE'));
