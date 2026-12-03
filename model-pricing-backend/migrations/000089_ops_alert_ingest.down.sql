DELETE FROM ops_alert_timeline WHERE actor_staff_id IS NULL;
ALTER TABLE ops_alert_timeline ALTER COLUMN actor_staff_id SET NOT NULL;
DROP TABLE ops_alert_receipt;
ALTER TABLE ops_alert_observation DROP COLUMN source_revision;
ALTER TABLE ops_alert_observation DROP COLUMN source_snapshot;
DROP INDEX ops_alert_group_active;
ALTER TABLE ops_alert_incident DROP COLUMN group_key;
DROP TABLE ops_alert_group;
