-- 本地演示库重置：清掉 v1 形态的旧业务数据，保留账号/权限/模型目录。
--
-- 背景（v2 任务 19 §2.1）：旧演示业务数据是 v1 形态（无控制快照、区域/商务依据不齐），
-- 继续为它补字段或写兼容分支没有价值。这里按「业务根」整体清空，用新数据走新版规则。
--
-- 保留（**不许删**）：
--   internal_staff / internal_staff_position / org_unit / account(INTERNAL) /
--   role / role_permission / role_grant / role_mutex / permission_point /
--   standard_model / standard_model_version / model_family / model_sku / model_alias / vendor /
--   cost_param / sys_config / schema_migrations
-- 删除：全部业务数据（供应商/客户/申报/资源/合同/授信/测试/正式配置/流程/待办/报价/审计流水…）
--
-- 执行前必须先用 pg_dump -Fc 备份（任务 19 §4）。
-- 顺序：先清「叶子 → 主干」，用单条 TRUNCATE ... CASCADE 交给 PG 处理外键，
--       不删的表不在清单里，因此不会被级联到（已验证 account 只被 login_session 引用）。



TRUNCATE TABLE
    -- 供应域交易与流程
    submission_row,
    submission_version,
    submission,
    resource,
    onboarding_node,
    onboarding_flow,
    onboarding_batch,
    plan,
    -- 供应商档案与配置
    supplier_formal_config,
    supplier_test_config_group,
    supplier_test_credential,
    supplier_platform_service,
    supplier_qualification,
    supplier_profile,
    supplier_alias,
    supplier,
    -- 客户域
    customer_quote_approval_row,
    customer_quote_approval,
    customer_quote_item,
    customer_quote,
    customer_price_book,
    customer_resource_link,
    customer_onboarding_model,
    customer_notification,
    customer_link,
    customer_profile,
    customer,
    -- 主体与商务
    subject_operator,
    legal_subject,
    contract,
    credit_txn,
    credit_line,
    -- 测试证据
    test_report,
    test_job,
    -- 报价 / 定价衍生数据
    quote_item,
    quote_component,
    quote_line,
    quote_sheet,
    quote_version,
    quote,
    price_book_item,
    price_book_component,
    price_book,
    price_version,
    price_upconduction,
    pricing_policy,
    cost_baseline,
    cost_component,
    margin_override,
    deposit_txn,
    -- 待办 / 通知 / 审批
    todo_task,
    notice_read,
    notice,
    approval_step,
    change_request,
    model_application,
    -- 归属流水与审计
    assignment_log,
    audit_log,
    operation_log,
    -- 基础设施残留（幂等键、任务队列、回调、旧同步）
    event_outbox,
    task_job,
    idempotency_key,
    webhook_event,
    open_api_token,
    sync_job,
    staging_price,
    fx_rate_lock,
    deprecation_impact,
    alert
RESTART IDENTITY CASCADE;

-- 会话全部失效：账号集合变了，旧 token 不应继续可用。
-- 必须先清会话，否则删账号会撞 login_session_account_id_fkey。
TRUNCATE TABLE login_session RESTART IDENTITY;

-- 供应商/客户门户账号随主体一起清掉；内部员工账号必须保留。
-- 注意：内部员工的 account.owner_type 是 'STAFF'（不是 'INTERNAL'，portal_type 才是 INTERNAL）。
-- 第一版按 portal_type 判断写错过一次，把全部账号删了；这里按 owner_type 判定并在注释里钉死。
DELETE FROM account WHERE owner_type <> 'STAFF';


