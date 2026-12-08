DO $$ BEGIN
 IF EXISTS(SELECT 1 FROM ops_owner_binding GROUP BY platform_id,external_user_id HAVING count(*)>1) THEN
  RAISE EXCEPTION 'Cannot downgrade ownership while users have multiple operators';
 END IF;
END $$;

ALTER TABLE ops_owner_binding
 DROP CONSTRAINT ops_owner_binding_user_staff_key,
 ADD CONSTRAINT ops_owner_binding_platform_id_external_user_id_key UNIQUE(platform_id,external_user_id),
 DROP COLUMN customer_name,
 DROP COLUMN customer_tag,
 DROP COLUMN remark;
