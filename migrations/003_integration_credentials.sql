CREATE TABLE integration_credentials (
    tenant_id bigint NOT NULL REFERENCES tenants ON DELETE CASCADE,
    name text NOT NULL CHECK (name IN ('umnico_token', 'yclients_partner_token', 'yclients_user_token')),
    ciphertext bytea NOT NULL,
    PRIMARY KEY (tenant_id, name)
);
