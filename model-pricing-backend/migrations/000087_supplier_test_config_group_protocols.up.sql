-- 000087：配置组自选接口协议（v2 任务 23，对齐 v0.2.3 原型）。
--
-- 背景：原型每个配置组自带 `protocols: [{id, path}]`，可全选/清空/勾选，路径还能单独改；
-- 改协议会让配置组版本 +1，旧测试证据随之失效。
--
-- 我们之前的行为：配置组只有 base_url / api_key，发单时 params 固定
-- `{"engine":"reference-protocolprobe-v1","concurrency":2}`，不传 probes，
-- 平台于是按**默认 3 种**协议探：openai-chat / openai-responses / anthropic-messages。
--
-- 真实报障（2026-12-01）：供应商模型是纯 OpenAI 协议，默认探测打到 anthropic-messages，
-- 中转站返回 403 permission_error → 平台汇总结论「无法判定」→ verdictOK 只认 pass
-- → 该行永远不通过 → 供应商提交不了。按原型，供应商只会勾前两条，压根不会去探 /v1/messages。
-- 所以这是实现缺失，不是数据问题。
--
-- 语义约定：
--   · id 取**平台**的 protocolprobe 目录（openai-chat / openai-responses / …），不存原型 id；
--   · path 可缺省 —— 缺省时平台按目录补，我们不替它猜；
--   · 空数组 = 未选择 → 发单时不传 probes → 沿用平台默认，**行为与迁移前完全一致**。
--     因此本迁移不需要回填任何数据，也不会破坏在途申报。

ALTER TABLE supplier_test_config_group
  ADD COLUMN protocols jsonb NOT NULL DEFAULT '[]'::jsonb;

COMMENT ON COLUMN supplier_test_config_group.protocols IS
  '接口协议选择：[{"id":"openai-chat","path":"/v1/chat/completions"}]。id 取平台的 protocolprobe 目录；path 可缺省（平台按目录补）。空数组 = 未选择，发单时不传 probes，沿用平台默认。';

-- 兜底约束：列必须是数组。
-- 应用层已经把 id/path/重复/上限都校验过了，这里只挡一种最难查的错：
-- 有人把它写成对象或字符串（`{"id":"openai-chat"}`），发单侧拼出非法 probes，
-- 平台直接 400，而错误现场离真正的原因很远。
-- ⚠️ 不在这里校验元素内部：PG 的 CHECK 不允许子查询（`NOT EXISTS (SELECT ...)` 会直接报
-- 「cannot use subquery in check constraint」），逐元素判断只能放应用层。
ALTER TABLE supplier_test_config_group
  ADD CONSTRAINT ck_stcg_protocols_is_array
  CHECK (jsonb_typeof(protocols) = 'array');
