CREATE TABLE ops_alert_group (key text PRIMARY KEY,definition jsonb NOT NULL,closed_through timestamptz);
ALTER TABLE ops_alert_incident ADD COLUMN group_key text REFERENCES ops_alert_group(key);
CREATE UNIQUE INDEX ops_alert_group_active ON ops_alert_incident(group_key) WHERE group_key IS NOT NULL AND status<>'RESOLVED';
ALTER TABLE ops_alert_observation ADD COLUMN source_revision integer NOT NULL DEFAULT 1 CHECK(source_revision>0);
ALTER TABLE ops_alert_observation ADD COLUMN source_snapshot jsonb;
CREATE TABLE ops_alert_receipt (
 source_id text NOT NULL,source_event_id text NOT NULL,digest text NOT NULL,result jsonb NOT NULL,
 received_at timestamptz NOT NULL DEFAULT now(),PRIMARY KEY(source_id,source_event_id)
);
ALTER TABLE ops_alert_timeline ALTER COLUMN actor_staff_id DROP NOT NULL;
