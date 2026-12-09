ALTER TABLE ops_owner_binding
 ADD COLUMN customer_name text NOT NULL DEFAULT '',
 ADD COLUMN customer_tag text NOT NULL DEFAULT '',
 ADD COLUMN remark text NOT NULL DEFAULT '';

UPDATE ops_owner_binding b SET customer_name=ls.legal_name
FROM customer_profile cp JOIN legal_subject ls ON ls.id=cp.subject_id
WHERE b.customer_profile_id=cp.id;

ALTER TABLE ops_owner_binding
 DROP CONSTRAINT ops_owner_binding_platform_id_external_user_id_key,
 ADD CONSTRAINT ops_owner_binding_user_staff_key UNIQUE(platform_id,external_user_id,ops_staff_id);
