-- 000084 down：撤掉主体属性与快照列（顺序与 up 相反）。
ALTER TABLE submission     DROP COLUMN IF EXISTS snapshot;
ALTER TABLE customer_quote DROP COLUMN IF EXISTS snapshot;

ALTER TABLE customer_profile DROP CONSTRAINT IF EXISTS ck_customer_subject_attribute;
ALTER TABLE customer_profile DROP COLUMN IF EXISTS subject_attribute;

ALTER TABLE supplier DROP CONSTRAINT IF EXISTS ck_supplier_subject_attribute;
ALTER TABLE supplier DROP COLUMN IF EXISTS subject_attribute;

COMMENT ON COLUMN supplier.settlement_currency IS '结算币种（原型：人民币 CNY / 美元 USD）';
COMMENT ON COLUMN customer_profile.settlement_currency IS '结算币种（原型：人民币 CNY / 美元 USD）';
COMMENT ON COLUMN supplier.region IS 'CN/OVERSEAS（一资源一地，主体也一地）';
COMMENT ON COLUMN customer_profile.region IS 'CN/OVERSEAS';
