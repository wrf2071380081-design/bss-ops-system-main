-- 000106：审批能力标记改由「角色」推导（2026-12-11）
--
-- 背景：000066 引入 internal_staff.can_approve_supplier / can_approve_customer_quote 时，
-- 只按**当时**的平台管理员/领导回填过一次。后来通过账号管理新建的领导（如黄富伟）
-- 只拿到了角色、没有这两个标记，于是工作台里看不到「审批」待办。
--
-- 本迁移只做数据回填，不改表结构：
--   持有 LEADER 或 PLATFORM_ADMIN（未过期授权）的人 → 两个标记置 true。
-- 写入侧（建号/授角色/收角色）由 repo.syncApproverFlags 同步，两边同源。
--
-- 幂等：只更新"角色对得上但标记还是 false"的行。

UPDATE internal_staff st
   SET can_approve_supplier = TRUE,
       can_approve_customer_quote = TRUE,
       updated_at = now()
 WHERE (st.can_approve_supplier = FALSE OR st.can_approve_customer_quote = FALSE)
   AND EXISTS (
       SELECT 1
         FROM role_grant g
         JOIN role r ON r.id = g.role_id
        WHERE g.staff_id = st.id
          AND (g.expires_at IS NULL OR g.expires_at > now())
          AND r.code IN ('LEADER', 'PLATFORM_ADMIN')
   );
