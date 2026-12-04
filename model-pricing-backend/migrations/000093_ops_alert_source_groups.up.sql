ALTER TABLE ops_alert_source_incident
    DROP CONSTRAINT ops_alert_source_incident_pkey,
    DROP CONSTRAINT ops_alert_source_incident_source_id_incident_id_key,
    ADD PRIMARY KEY (source_id, source_incident_id, incident_id);
