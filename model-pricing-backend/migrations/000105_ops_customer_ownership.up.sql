CREATE TABLE ops_owner_customer (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 name text NOT NULL UNIQUE
);

ALTER TABLE ops_owner_binding
 DROP CONSTRAINT ops_owner_binding_platform_id_check,
 DROP CONSTRAINT ops_owner_binding_external_user_id_check,
 DROP CONSTRAINT ops_owner_binding_user_staff_key,
 ALTER COLUMN platform_id SET DEFAULT '',
 ALTER COLUMN external_user_id SET DEFAULT '',
 ALTER COLUMN ops_staff_id DROP NOT NULL,
 ADD COLUMN ownership_customer_id bigint REFERENCES ops_owner_customer(id),
 ADD COLUMN owner_phone text NOT NULL DEFAULT '',
 ADD COLUMN wecom_account text NOT NULL DEFAULT '',
 ADD COLUMN customer_based boolean NOT NULL DEFAULT false;

INSERT INTO ops_owner_customer(name)
SELECT DISTINCT trim(customer_name) FROM ops_owner_binding WHERE trim(customer_name)<>'';
UPDATE ops_owner_binding b SET ownership_customer_id=c.id,customer_name=c.name,customer_based=true
FROM ops_owner_customer c WHERE trim(b.customer_name)=c.name;

CREATE UNIQUE INDEX ops_owner_binding_relation_key ON ops_owner_binding
 (platform_id,external_user_id,coalesce(ownership_customer_id,0),coalesce(ops_staff_id,0))
 WHERE (platform_id<>'' AND external_user_id<>'') OR (ownership_customer_id IS NOT NULL AND ops_staff_id IS NOT NULL);
CREATE INDEX ops_owner_binding_customer ON ops_owner_binding(ownership_customer_id);

CREATE TABLE ops_owner_customer_responsible (
 customer_id bigint NOT NULL REFERENCES ops_owner_customer(id),
 staff_id bigint NOT NULL REFERENCES internal_staff(id),
 phone text NOT NULL DEFAULT '',
 wecom_account text NOT NULL DEFAULT '',
 updated_by bigint NOT NULL REFERENCES internal_staff(id),
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(customer_id,staff_id)
);
INSERT INTO ops_owner_customer_responsible(customer_id,staff_id,updated_by)
SELECT DISTINCT ON (ownership_customer_id,ops_staff_id) ownership_customer_id,ops_staff_id,updated_by
FROM ops_owner_binding WHERE ownership_customer_id IS NOT NULL AND ops_staff_id IS NOT NULL
ORDER BY ownership_customer_id,ops_staff_id,updated_at DESC,id DESC;
