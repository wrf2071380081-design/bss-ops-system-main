-- 000110：删除 role.data_scope（数据域彻底退役）
--
-- 2026-12-11 角色收敛时已确认：data_scope 从未真正生效（陈乐/周宁/沈安能看到同一客户），
-- 客户与客户报价改为「看全开、改按责任」，供应商/财务也在 2026-12-14 统一为读全开。
-- 留着这一列只会让人以为它还有约束力，所以连列一起删。
--
-- 代码侧同步删除：auth.DataScope / Snapshot.data_scope / Operator.dataScope /
-- middleware.DataScope 中间件 / 三个域 OwnerScope 的范围字段 / 各仓储的范围过滤。
-- 角色新增只需配权限点，不再需要填数据域。
ALTER TABLE role DROP COLUMN IF EXISTS data_scope;
