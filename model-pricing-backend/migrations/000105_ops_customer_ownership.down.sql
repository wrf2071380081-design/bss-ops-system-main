DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM ops_owner_binding WHERE platform_id='' OR external_user_id='' OR ops_staff_id IS NULL OR owner_phone<>'' OR wecom_account<>'')
 OR EXISTS (SELECT 1 FROM ops_owner_binding GROUP BY platform_id,external_user_id,ops_staff_id HAVING count(*)>1) THEN
  RAISE EXCEPTION 'Customer ownership data cannot be represented by v103; export and reconcile before rollback';
 END IF;
END $$;
DROP TABLE ops_owner_customer_responsible;
DROP INDEX ops_owner_binding_relation_key;
DROP INDEX ops_owner_binding_customer;
ALTER TABLE ops_owner_binding
 DROP COLUMN ownership_customer_id,
 DROP COLUMN owner_phone,
 DROP COLUMN wecom_account,
 DROP COLUMN customer_based,
 ALTER COLUMN ops_staff_id SET NOT NULL,
 ALTER COLUMN platform_id DROP DEFAULT,
 ALTER COLUMN external_user_id DROP DEFAULT,
 ADD CHECK(length(trim(platform_id))>0),
 ADD CHECK(length(trim(external_user_id))>0),
 ADD CONSTRAINT ops_owner_binding_user_staff_key UNIQUE(platform_id,external_user_id,ops_staff_id);
DROP TABLE ops_owner_customer;
