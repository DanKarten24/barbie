CREATE TABLE pilot_conversations (
    tenant_id bigint NOT NULL REFERENCES tenants ON DELETE CASCADE,
    login text NOT NULL,
    id text NOT NULL,
    source text NOT NULL CHECK (source IN ('fixture', 'yclients')),
    version bigint NOT NULL DEFAULT 0,
    state jsonb NOT NULL DEFAULT '{}',
    PRIMARY KEY (tenant_id, login, id)
);
CREATE TABLE pilot_turns (
    tenant_id bigint NOT NULL,
    login text NOT NULL,
    conversation_id text NOT NULL,
    version bigint NOT NULL,
    request_id text NOT NULL,
    turn jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_id, login, conversation_id, version),
    UNIQUE (tenant_id, login, conversation_id, request_id),
    FOREIGN KEY (tenant_id, login, conversation_id)
        REFERENCES pilot_conversations (tenant_id, login, id) ON DELETE CASCADE
);

