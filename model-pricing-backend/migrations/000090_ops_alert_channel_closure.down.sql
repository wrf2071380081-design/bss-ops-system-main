BEGIN;
ALTER TABLE ops_alert_incident DROP CONSTRAINT ops_alert_medium_channel_only;
ALTER TABLE ops_alert_incident DROP CONSTRAINT ops_alert_incident_severity_check;
ALTER TABLE ops_alert_incident ADD CONSTRAINT ops_alert_incident_severity_check CHECK(severity IN ('HIGH','LOW'));
DROP INDEX ops_alert_channel_sections;
ALTER TABLE ops_alert_incident DROP CONSTRAINT ops_alert_recovery_time;
ALTER TABLE ops_alert_incident DROP COLUMN recovered_at;
ALTER TABLE ops_alert_incident DROP COLUMN recovery_status;
COMMIT;
