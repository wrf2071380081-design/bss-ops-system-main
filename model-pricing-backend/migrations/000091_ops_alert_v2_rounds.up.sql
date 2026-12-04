BEGIN;
DO $$
BEGIN
 IF EXISTS (SELECT group_key FROM ops_alert_incident WHERE group_key IS NOT NULL AND kind='CHANNEL_ERROR' AND severity='HIGH' AND NOT(status='RESOLVED' AND recovery_status='RECOVERED') GROUP BY group_key HAVING count(*)>1) THEN
  RAISE EXCEPTION 'Existing same-group unclosed channel alerts require reconciliation before V2 migration';
 END IF;
END $$;
DROP INDEX ops_alert_group_active;
CREATE UNIQUE INDEX ops_alert_group_active ON ops_alert_incident(group_key) WHERE group_key IS NOT NULL AND ((kind='CHANNEL_ERROR' AND severity='HIGH' AND NOT(status='RESOLVED' AND recovery_status='RECOVERED')) OR ((kind<>'CHANNEL_ERROR' OR severity<>'HIGH') AND status<>'RESOLVED'));
UPDATE ops_alert_incident i SET pending_count=CASE WHEN status='RESOLVED' AND recovery_status='RECOVERED' THEN 0 ELSE (SELECT count(*) FROM ops_alert_observation WHERE incident_id=i.id) END WHERE kind='CHANNEL_ERROR' AND severity='HIGH';
UPDATE ops_alert_group g SET closed_through=(SELECT max(greatest(i.recovered_at,(SELECT max(observed_at) FROM ops_alert_observation WHERE incident_id=i.id))) FROM ops_alert_incident i WHERE i.group_key=g.key AND i.kind='CHANNEL_ERROR' AND i.severity='HIGH' AND i.status='RESOLVED' AND i.recovery_status='RECOVERED') WHERE EXISTS(SELECT 1 FROM ops_alert_incident i WHERE i.group_key=g.key AND i.kind='CHANNEL_ERROR' AND i.severity='HIGH');
COMMIT;
