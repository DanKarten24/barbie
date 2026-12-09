CREATE TABLE app_alerts (
 id bigserial PRIMARY KEY, tenant_id bigint NOT NULL REFERENCES tenants ON DELETE CASCADE,
 created_at timestamptz NOT NULL DEFAULT now(), component text NOT NULL, detail text NOT NULL
);
CREATE INDEX app_alerts_recent ON app_alerts(tenant_id,created_at DESC);
CREATE INDEX pilot_recent ON pilot_turns(tenant_id,created_at DESC);