-- 如已有未绑定供货资源的服务，须先核实并补齐真实关系，不能用报价来源冒充。
DO $$
BEGIN
 IF EXISTS (SELECT FROM customer_resource_link WHERE resource_id IS NULL) THEN
   RAISE EXCEPTION '尚有客户服务未登记真实供货资源，不能恢复非空约束';
 END IF;
END $$;
ALTER TABLE customer_resource_link ALTER COLUMN resource_id SET NOT NULL;
ALTER TABLE customer_resource_link DROP CONSTRAINT IF EXISTS ck_crl_quote_or_supply;
