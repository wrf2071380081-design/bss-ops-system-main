CREATE TABLE ops_alert_source_incident (
    source_id text NOT NULL,
    source_incident_id text NOT NULL,
    incident_id bigint NOT NULL REFERENCES ops_alert_incident(id) ON DELETE CASCADE,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (source_id, source_incident_id),
    UNIQUE (source_id, incident_id)
);
