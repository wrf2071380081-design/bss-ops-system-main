-- 000107：账号体系收敛 —— 6 个业务角色
--
-- 产品口径（2026-12-11）：只有 LEADER/SALES/OPS/FINANCE/TECH/BUSINESS 六个业务角色，
-- 「超管」并入 LEADER；STAFF（员工）取消（基础查看权限并到各业务角色）。
--
-- 旧 → 新 映射：
--   PLATFORM_ADMIN + LEADER                        → LEADER   （超管不再单独存在）
--   MODEL_OPS + PRICING_OP + OPS_ADMIN + RETRO_OP  → OPS
--   PROCUREMENT                                     → BUSINESS （商务）
--   SALES / FINANCE                                 → 原样保留
--   TECH                                            → 新建（技术，原先没有对应角色）
--   STAFF                                           → 删除（17 个权限点并到 5 个业务角色）
--   AUDIT_READONLY                                  → 删除（权限不并；持有者改挂 LEADER）
--   SUPPLIER / CUSTOMER                             → 不动（门户角色）
--
-- 幂等：全部用 WHERE NOT EXISTS / ON CONFLICT 语义，重复跑不报错。
-- 本迁移只动账号/角色数据，不碰业务表。

-- ---------------------------------------------------------------
-- 1) 目标角色就位（已存在则跳过）
-- ---------------------------------------------------------------
INSERT INTO role (code, name, data_scope, is_functional)
SELECT 'LEADER', '领导', 'ALL', true
 WHERE NOT EXISTS (SELECT 1 FROM role WHERE code = 'LEADER');

INSERT INTO role (code, name, data_scope, is_functional)
SELECT 'SALES', '销售', 'SELF', false
 WHERE NOT EXISTS (SELECT 1 FROM role WHERE code = 'SALES');

INSERT INTO role (code, name, data_scope, is_functional)
SELECT 'OPS', '运营', 'ALL', true
 WHERE NOT EXISTS (SELECT 1 FROM role WHERE code = 'OPS');

INSERT INTO role (code, name, data_scope, is_functional)
SELECT 'FINANCE', '财务', 'ALL', true
 WHERE NOT EXISTS (SELECT 1 FROM role WHERE code = 'FINANCE');

INSERT INTO role (code, name, data_scope, is_functional)
SELECT 'TECH', '技术', 'ALL', true
 WHERE NOT EXISTS (SELECT 1 FROM role WHERE code = 'TECH');

INSERT INTO role (code, name, data_scope, is_functional)
SELECT 'BUSINESS', '商务', 'SELF', false
 WHERE NOT EXISTS (SELECT 1 FROM role WHERE code = 'BUSINESS');

-- ---------------------------------------------------------------
-- 2) 权限点取并集（只加不删，避免丢权限）
--    统一用 (目标, 源) 的笛卡尔写法，插入前 NOT EXISTS 去重
-- ---------------------------------------------------------------
INSERT INTO role_permission (role_id, permission_point_id)
SELECT DISTINCT tgt.id, rp.permission_point_id
  FROM role_permission rp
  JOIN role src ON src.id = rp.role_id
  JOIN role tgt ON tgt.code = CASE src.code
        WHEN 'PLATFORM_ADMIN' THEN 'LEADER'
        WHEN 'LEADER'         THEN 'LEADER'
        WHEN 'MODEL_OPS'      THEN 'OPS'
        WHEN 'PRICING_OP'     THEN 'OPS'
        WHEN 'OPS_ADMIN'      THEN 'OPS'
        WHEN 'RETRO_OP'       THEN 'OPS'
        WHEN 'PROCUREMENT'    THEN 'BUSINESS'
        ELSE NULL
      END
 WHERE src.code IN ('PLATFORM_ADMIN','LEADER','MODEL_OPS','PRICING_OP','OPS_ADMIN','RETRO_OP','PROCUREMENT')
   AND NOT EXISTS (
       SELECT 1 FROM role_permission x
        WHERE x.role_id = tgt.id AND x.permission_point_id = rp.permission_point_id
   );

-- STAFF 的基础查看/编辑权限并到 5 个业务角色（否则删了 STAFF 之后 SALES 看不了东西）
INSERT INTO role_permission (role_id, permission_point_id)
SELECT DISTINCT tgt.id, rp.permission_point_id
  FROM role_permission rp
  JOIN role src ON src.id = rp.role_id AND src.code = 'STAFF'
  JOIN role tgt ON tgt.code IN ('SALES','OPS','FINANCE','TECH','BUSINESS')
 WHERE NOT EXISTS (
     SELECT 1 FROM role_permission x
      WHERE x.role_id = tgt.id AND x.permission_point_id = rp.permission_point_id
 );

-- ---------------------------------------------------------------
-- 3) role_grant 改挂目标角色
--    role_grant 无唯一约束，按「同一员工同一目标角色」去重，避免重复行
-- ---------------------------------------------------------------
INSERT INTO role_grant (staff_id, role_id, granted_by, granted_at, created_at, updated_at)
SELECT DISTINCT g.staff_id, tgt.id, g.granted_by, g.granted_at, g.created_at, g.updated_at
  FROM role_grant g
  JOIN role src ON src.id = g.role_id
  JOIN role tgt ON tgt.code = CASE src.code
        WHEN 'PLATFORM_ADMIN' THEN 'LEADER'
        WHEN 'LEADER'         THEN 'LEADER'
        WHEN 'MODEL_OPS'      THEN 'OPS'
        WHEN 'PRICING_OP'     THEN 'OPS'
        WHEN 'OPS_ADMIN'      THEN 'OPS'
        WHEN 'RETRO_OP'       THEN 'OPS'
        WHEN 'PROCUREMENT'    THEN 'BUSINESS'
        WHEN 'AUDIT_READONLY' THEN 'LEADER'
        ELSE NULL
      END
 WHERE src.code IN ('PLATFORM_ADMIN','LEADER','MODEL_OPS','PRICING_OP','OPS_ADMIN','RETRO_OP','PROCUREMENT','AUDIT_READONLY')
   AND NOT EXISTS (
       SELECT 1 FROM role_grant x
        WHERE x.staff_id = g.staff_id AND x.role_id = tgt.id
   );

-- STAFF 只是基础身份，不产生新的业务角色：持有者原本就另有业务角色，
-- 这里只兜底「只有 STAFF 没有任何业务角色」的人给 SALES（否则删完就没权限了）。
INSERT INTO role_grant (staff_id, role_id, granted_by, granted_at, created_at, updated_at)
SELECT st.staff_id, tgt.id, 49, now(), now(), now()
  FROM (SELECT DISTINCT g.staff_id
          FROM role_grant g JOIN role r ON r.id = g.role_id
         WHERE r.code = 'STAFF') st
  JOIN role tgt ON tgt.code = 'SALES'
 WHERE NOT EXISTS (
     SELECT 1 FROM role_grant x
      JOIN role xr ON xr.id = x.role_id
     WHERE x.staff_id = st.staff_id
       AND xr.code NOT IN ('STAFF','SUPPLIER','CUSTOMER')
 );

-- ---------------------------------------------------------------
-- 4) 互斥对按新 code 重写（内控：销售 ↔ 运营、销售 ↔ 商务）
--    旧 code（PRICING_OP / PROCUREMENT）的行一并清掉
-- ---------------------------------------------------------------
DELETE FROM role_mutex WHERE role_a IN ('PLATFORM_ADMIN','MODEL_OPS','PRICING_OP','OPS_ADMIN','RETRO_OP','PROCUREMENT','STAFF','AUDIT_READONLY','LEADER','OPS','BUSINESS')
                      OR role_b IN ('PLATFORM_ADMIN','MODEL_OPS','PRICING_OP','OPS_ADMIN','RETRO_OP','PROCUREMENT','STAFF','AUDIT_READONLY','LEADER','OPS','BUSINESS');

INSERT INTO role_mutex (role_a, role_b)
SELECT v.a, v.b
  FROM (VALUES ('SALES','OPS'), ('SALES','BUSINESS')) AS v(a,b)
 WHERE NOT EXISTS (
     SELECT 1 FROM role_mutex m
      WHERE (m.role_a = v.a AND m.role_b = v.b) OR (m.role_a = v.b AND m.role_b = v.a)
 );

-- 4b) 去重：同一员工同一角色只留一行
--    上面的 SELECT DISTINCT 含 granted_at/created_at，时间戳不同就合并不掉，
--    一个人同时有 MODEL_OPS + PRICING_OP 时会插入两条 OPS（2026-12-14 测试服务器实测）。
DELETE FROM role_grant a
 USING role_grant b
 WHERE a.staff_id = b.staff_id
   AND a.role_id  = b.role_id
   AND a.id > b.id;

-- ---------------------------------------------------------------
-- 5) 删除被合并/取消的角色（先清子表，角色行最后删）
-- ---------------------------------------------------------------
DELETE FROM role_permission
 WHERE role_id IN (SELECT id FROM role WHERE code IN ('PLATFORM_ADMIN','MODEL_OPS','PRICING_OP','OPS_ADMIN','RETRO_OP','PROCUREMENT','STAFF','AUDIT_READONLY'));

DELETE FROM role_grant
 WHERE role_id IN (SELECT id FROM role WHERE code IN ('PLATFORM_ADMIN','MODEL_OPS','PRICING_OP','OPS_ADMIN','RETRO_OP','PROCUREMENT','STAFF','AUDIT_READONLY'));

DELETE FROM role
 WHERE code IN ('PLATFORM_ADMIN','MODEL_OPS','PRICING_OP','OPS_ADMIN','RETRO_OP','PROCUREMENT','STAFF','AUDIT_READONLY');

-- 审批能力标记按新角色重算（与 repo.syncApproverFlags 同一口径）
UPDATE internal_staff st
   SET can_approve_supplier = EXISTS (
           SELECT 1 FROM role_grant g JOIN role r ON r.id = g.role_id
            WHERE g.staff_id = st.id AND (g.expires_at IS NULL OR g.expires_at > now())
              AND r.code = 'LEADER'),
       can_approve_customer_quote = EXISTS (
           SELECT 1 FROM role_grant g JOIN role r ON r.id = g.role_id
            WHERE g.staff_id = st.id AND (g.expires_at IS NULL OR g.expires_at > now())
              AND r.code = 'LEADER'),
       updated_at = now();
