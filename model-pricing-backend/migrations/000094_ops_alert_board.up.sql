CREATE TABLE IF NOT EXISTS ops_alert_incident (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 kind text NOT NULL CHECK(kind IN ('CHANNEL_ERROR','CUSTOMER_SURGE')),
 severity text NOT NULL CHECK(severity IN ('HIGH','LOW')),
 platform text NOT NULL,
 snapshot jsonb NOT NULL CHECK(jsonb_typeof(snapshot)='object'),
 owner_staff_id bigint REFERENCES internal_staff(id),
 status text NOT NULL DEFAULT 'OPEN' CHECK(status IN ('OPEN','HANDLING','RESOLVED')),
 first_triggered_at timestamptz NOT NULL,
 resolved_at timestamptz,
 pending_count integer NOT NULL DEFAULT 0 CHECK(pending_count>=0),
 workflow_revision integer NOT NULL DEFAULT 1 CHECK(workflow_revision>0)
);
CREATE INDEX IF NOT EXISTS ops_alert_board_list ON ops_alert_incident(kind,status,severity,first_triggered_at DESC,id DESC);
CREATE TABLE IF NOT EXISTS ops_alert_observation (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 incident_id bigint NOT NULL REFERENCES ops_alert_incident(id),
 observed_at timestamptz NOT NULL,
 payload jsonb NOT NULL CHECK(jsonb_typeof(payload)='object'),
 UNIQUE(incident_id,observed_at)
);
CREATE INDEX IF NOT EXISTS ops_alert_observation_history ON ops_alert_observation(incident_id,observed_at DESC,id DESC);
CREATE TABLE IF NOT EXISTS ops_alert_timeline (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 incident_id bigint NOT NULL REFERENCES ops_alert_incident(id),
 actor_staff_id bigint NOT NULL REFERENCES internal_staff(id),
 actor_name text NOT NULL,
 action text NOT NULL,
 at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS ops_alert_timeline_event ON ops_alert_timeline(incident_id,at,id);
CREATE TABLE IF NOT EXISTS ops_owner_binding (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 platform_id text NOT NULL CHECK(length(trim(platform_id))>0),
 external_user_id text NOT NULL CHECK(length(trim(external_user_id))>0),
 customer_profile_id bigint REFERENCES customer_profile(id),
 ops_staff_id bigint NOT NULL REFERENCES internal_staff(id),
 revision integer NOT NULL DEFAULT 1,
 updated_by bigint NOT NULL REFERENCES internal_staff(id),
 updated_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE(platform_id,external_user_id)
);
