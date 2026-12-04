-- 000100: 标准模型加「系列」
--
-- 来源：61_平台标准模型目录与各档售价.xlsx 第 6 列「系列」，179 个模型 100% 有值，
-- 与库内 official_id 可匹配 168/169。原型「标准模型详情」有「系列 / 官方版本」一栏。
-- 官方版本、别名在源数据中不存在，故只加系列。
ALTER TABLE standard_model ADD COLUMN IF NOT EXISTS series varchar(128);
