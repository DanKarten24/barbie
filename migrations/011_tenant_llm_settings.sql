ALTER TABLE integration_credentials DROP CONSTRAINT integration_credentials_name_check;
ALTER TABLE integration_credentials ADD CONSTRAINT integration_credentials_name_check
    CHECK (name IN ('umnico_token', 'yclients_partner_token', 'yclients_user_token', 'polza_api_key'));

CREATE TABLE tenant_llm_settings (
    tenant_id bigint PRIMARY KEY REFERENCES tenants ON DELETE CASCADE,
    provider text NOT NULL CHECK (provider IN ('local', 'polza')),
    router_model text NOT NULL,
    extraction_model text NOT NULL,
    orchestrator_model text NOT NULL,
    ux_model text NOT NULL
);

