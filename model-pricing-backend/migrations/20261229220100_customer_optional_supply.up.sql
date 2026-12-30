-- 客户服务可只有正式报价。报价资源只作为计价依据，原有供货关系不动。
ALTER TABLE customer_resource_link ALTER COLUMN resource_id DROP NOT NULL;
DO $$
BEGIN
 IF NOT EXISTS (SELECT FROM pg_constraint WHERE conrelid='customer_resource_link'::regclass AND conname='ck_crl_quote_or_supply') THEN
   ALTER TABLE customer_resource_link ADD CONSTRAINT ck_crl_quote_or_supply CHECK (resource_id IS NOT NULL OR quote_id IS NOT NULL);
 END IF;
END $$;
