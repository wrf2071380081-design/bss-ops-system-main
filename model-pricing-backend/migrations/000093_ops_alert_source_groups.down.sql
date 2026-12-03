ALTER TABLE ops_alert_source_incident
    DROP CONSTRAINT ops_alert_source_incident_pkey,
    ADD PRIMARY KEY (source_id, source_incident_id),
    ADD UNIQUE (source_id, incident_id);
