CREATE TABLE conversation_memory (
    tenant_id bigint NOT NULL REFERENCES tenants ON DELETE CASCADE,
    scope text NOT NULL,
    digest text NOT NULL,
    message_count integer NOT NULL CHECK (message_count > 0),
    facts jsonb NOT NULL,
    PRIMARY KEY (tenant_id, scope, digest)
);
