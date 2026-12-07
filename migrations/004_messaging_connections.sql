CREATE TABLE messaging_connections (
    tenant_id bigint PRIMARY KEY REFERENCES tenants ON DELETE CASCADE,
    provider text NOT NULL CHECK (provider <> '')
);

INSERT INTO messaging_connections (tenant_id, provider)
SELECT tenant_id, 'umnico' FROM integration_credentials WHERE name = 'umnico_token';
