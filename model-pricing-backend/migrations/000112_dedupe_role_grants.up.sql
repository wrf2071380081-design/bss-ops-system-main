-- 000112：清掉 role_grant 的历史重复行（2026-12-14）
--
-- 背景：000107 合并角色时用 SELECT DISTINCT 去重，但 DISTINCT 比较的是整行，
-- granted_at/created_at 不同就合并不掉，于是「一个人同时有 MODEL_OPS + PRICING_OP」
-- 会得到两条 OPS（测试服务器实测：LEADER,OPS,OPS）。
-- 000107 已补上去重，本迁移负责清理已经跑过旧 000107 的环境（幂等）。
DELETE FROM role_grant a
 USING role_grant b
 WHERE a.staff_id = b.staff_id
   AND a.role_id  = b.role_id
   AND a.id > b.id;
