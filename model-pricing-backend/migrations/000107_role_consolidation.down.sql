-- 000107 回滚：恢复被合并/删除的角色骨架。
--
-- 能恢复的：
--   · 角色行（code / name / data_scope / is_functional）
--   · 互斥对（PRICING_OP / PROCUREMENT 两对旧口径）
-- 恢复不了的：
--   · 每个员工原本各自持有哪几个旧角色（合并时已经并成了新角色，无法拆分）
--   · 角色权限点的原始明细（合并是取并集，回滚时只能按"旧角色 -> 授权目标"反向减，
--     减错了会误删后来授的权限，所以这里不反向减，只保留并集）
-- 需要精确回退请用备份（pg_dump）恢复。

INSERT INTO role (code, name, data_scope, is_functional)
SELECT 'PLATFORM_ADMIN', '平台管理员', 'ALL', true
 WHERE NOT EXISTS (SELECT 1 FROM role WHERE code = 'PLATFORM_ADMIN');
INSERT INTO role (code, name, data_scope, is_functional)
SELECT 'MODEL_OPS', '模型运营', 'ALL', true
 WHERE NOT EXISTS (SELECT 1 FROM role WHERE code = 'MODEL_OPS');
INSERT INTO role (code, name, data_scope, is_functional)
SELECT 'PRICING_OP', '定价运营', 'ALL', true
 WHERE NOT EXISTS (SELECT 1 FROM role WHERE code = 'PRICING_OP');
INSERT INTO role (code, name, data_scope, is_functional)
SELECT 'OPS_ADMIN', '运营管理员', 'ALL', true
 WHERE NOT EXISTS (SELECT 1 FROM role WHERE code = 'OPS_ADMIN');
INSERT INTO role (code, name, data_scope, is_functional)
SELECT 'RETRO_OP', '补录专员', 'SELF', false
 WHERE NOT EXISTS (SELECT 1 FROM role WHERE code = 'RETRO_OP');
INSERT INTO role (code, name, data_scope, is_functional)
SELECT 'PROCUREMENT', '采购', 'SELF', false
 WHERE NOT EXISTS (SELECT 1 FROM role WHERE code = 'PROCUREMENT');
INSERT INTO role (code, name, data_scope, is_functional)
SELECT 'STAFF', '员工', 'ALL', true
 WHERE NOT EXISTS (SELECT 1 FROM role WHERE code = 'STAFF');
INSERT INTO role (code, name, data_scope, is_functional)
SELECT 'AUDIT_READONLY', '审计只读', 'ALL', true
 WHERE NOT EXISTS (SELECT 1 FROM role WHERE code = 'AUDIT_READONLY');

DELETE FROM role_mutex WHERE role_a IN ('SALES','OPS','BUSINESS') OR role_b IN ('SALES','OPS','BUSINESS');
INSERT INTO role_mutex (role_a, role_b)
SELECT v.a, v.b
  FROM (VALUES ('SALES','PRICING_OP'), ('SALES','PROCUREMENT')) AS v(a,b)
 WHERE NOT EXISTS (
     SELECT 1 FROM role_mutex m
      WHERE (m.role_a = v.a AND m.role_b = v.b) OR (m.role_a = v.b AND m.role_b = v.a)
 );
