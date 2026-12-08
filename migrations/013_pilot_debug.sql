CREATE TABLE tenant_debug_settings (
    tenant_id bigint PRIMARY KEY REFERENCES tenants ON DELETE CASCADE,
    enabled boolean NOT NULL,
    changed_by text NOT NULL,
    changed_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE pilot_turn_debug (
    tenant_id bigint NOT NULL,
    login text NOT NULL,
    conversation_id text NOT NULL,
    version bigint NOT NULL,
    payloads jsonb NOT NULL,
    expires_at timestamptz NOT NULL DEFAULT now() + interval '7 days',
    PRIMARY KEY (tenant_id, login, conversation_id, version),
    FOREIGN KEY (tenant_id, login, conversation_id, version)
        REFERENCES pilot_turns (tenant_id, login, conversation_id, version) ON DELETE CASCADE
);
CREATE INDEX pilot_turn_debug_expiry ON pilot_turn_debug (expires_at);
