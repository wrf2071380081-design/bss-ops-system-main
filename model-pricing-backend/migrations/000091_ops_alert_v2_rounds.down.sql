BEGIN;
DROP INDEX ops_alert_group_active;
CREATE UNIQUE INDEX ops_alert_group_active ON ops_alert_incident(group_key) WHERE group_key IS NOT NULL AND status<>'RESOLVED';
COMMIT;
