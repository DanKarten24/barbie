CREATE TABLE bot_debug_traces (
    tenant_id bigint NOT NULL REFERENCES tenants ON DELETE CASCADE,
    trace_id text NOT NULL,
    source text NOT NULL CHECK (source IN ('dialog_preview', 'dialog_replay', 'test_panel')),
    login text NOT NULL,
    conversation_id text NOT NULL,
    through_message_id bigint NOT NULL,
    turn jsonb NOT NULL,
    payloads jsonb NOT NULL,
    expires_at timestamptz NOT NULL,
    PRIMARY KEY (tenant_id, trace_id)
);
CREATE INDEX bot_debug_traces_expiry ON bot_debug_traces (expires_at);

UPDATE pilot_turn_debug
SET expires_at = LEAST(expires_at,
    (date_trunc('day', now() AT TIME ZONE 'Europe/Moscow') + interval '1 day') AT TIME ZONE 'Europe/Moscow');
