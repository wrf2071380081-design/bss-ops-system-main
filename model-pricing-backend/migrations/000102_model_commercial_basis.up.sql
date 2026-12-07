-- 000102: 商业基准（内部确认的计价依据，带版本/确认人/差异）
--
-- 产品依据 01 §54–56：
--   · 官方计费是外部事实，每行保留原厂名称/定义/分类/原币/价格/单位/计价基数/适用条件/来源与版本；
--   · 有权内部人员核对后**确认商业基准**，记录版本、来源、确认人/时间、差异；
--   · 官方资料更新**不直接生效商业价**，已有合法依据继续有效；
--   · 缺基准的模型仍可申报/接入（冻结原采购倍率），但客户正式报价不得导出（§56-6，二期做）。
--
-- 一期只做「能确认、能看、官方变动只提示」，**不碰报价取价**：
-- customer_quote_item.unit_price 的生成口径一行都不改。
CREATE TABLE IF NOT EXISTS model_commercial_basis (
    id                bigserial   PRIMARY KEY,
    standard_model_id bigint      NOT NULL REFERENCES standard_model(id),
    version_no        integer     NOT NULL,
    currency          varchar(8)  NOT NULL,
    -- items：确认后的计价行（与官方计费行对齐，另加确认信息）
    items             jsonb       NOT NULL,
    -- basis_source：依据来源（官方文档 URL / 合同编号 / 内部核定单号）
    basis_source      text        NOT NULL,
    confirmed_by      bigint      NOT NULL,
    confirmed_at      timestamptz NOT NULL,
    -- official_snapshot：确认那一刻钉住的官方计费快照。
    -- 任务书写的是「与当时官方计费的差异快照 official_diff」，但要判断
    -- 「确认之后官方有没有变」必须留有当时的原始快照，否则只能拿基准行去比，
    -- 会让「人工改过价的行」永远显示成"官方变动"。故一并落快照。
    official_snapshot jsonb       NOT NULL,
    -- official_diff：确认时相对上一版基准（首次相对官方）的差异，供追溯
    official_diff     jsonb,
    superseded_at     timestamptz,
    created_at        timestamptz NOT NULL DEFAULT now()
);

-- 一个模型只能有一条有效基准
CREATE UNIQUE INDEX IF NOT EXISTS uk_basis_current
    ON model_commercial_basis (standard_model_id) WHERE superseded_at IS NULL;

CREATE UNIQUE INDEX IF NOT EXISTS uk_basis_version
    ON model_commercial_basis (standard_model_id, version_no);
