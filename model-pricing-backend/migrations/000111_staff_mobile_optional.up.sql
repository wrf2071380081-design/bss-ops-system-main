-- 000111：internal_staff.mobile 改为选填（2026-12-14）
--
-- 背景：内部人员用 login_id + 密码登录，手机号不参与鉴权、不参与短信。
-- 开账号时强求手机号是多余门槛。字段保留（方便联系/将来通知），但允许为空。
--
-- 原 uk_staff_mobile 是普通唯一索引，多个空串会互相冲突；
-- 改成部分唯一索引：只对非空手机号保证唯一。

DROP INDEX IF EXISTS uk_staff_mobile;
CREATE UNIQUE INDEX uk_staff_mobile ON internal_staff(mobile) WHERE mobile <> '';
