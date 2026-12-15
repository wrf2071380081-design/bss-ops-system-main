-- 000108 回滚：重建「业务岗位」表（结构与 000070 一致）。
-- 注意：表内数据在 up 时已删除，无法恢复；如需历史值请用备份。
CREATE TABLE IF NOT EXISTS internal_staff_position (
    staff_id   bigint      not null references internal_staff (id) on delete cascade,
    position   varchar(16) not null,
    created_at timestamptz not null default now(),
    primary key (staff_id, position),
    constraint ck_staff_position check (position in ('OPS','BIZ','SALES'))
);
CREATE INDEX IF NOT EXISTS idx_staff_position_position ON internal_staff_position (position);
