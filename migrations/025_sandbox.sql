CREATE TABLE sandbox_dialogs (
    tenant_id bigint NOT NULL REFERENCES tenants ON DELETE CASCADE,
    login text NOT NULL,
    revision text NOT NULL,
    lines jsonb NOT NULL DEFAULT '[]',
    PRIMARY KEY (tenant_id, login)
);
