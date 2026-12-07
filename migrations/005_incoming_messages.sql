CREATE TABLE messaging_webhooks (
    tenant_id bigint NOT NULL REFERENCES tenants ON DELETE CASCADE,
    provider text NOT NULL,
    account_id text NOT NULL,
    PRIMARY KEY (tenant_id, provider),
    UNIQUE (provider, account_id)
);

CREATE TABLE incoming_messages (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id bigint NOT NULL REFERENCES tenants ON DELETE CASCADE,
    provider text NOT NULL,
    account_id text NOT NULL,
    conversation_id text NOT NULL,
    channel_id text NOT NULL,
    message_id text,
    webhook_id text,
    sender text NOT NULL,
    body text NOT NULL,
    has_attachments boolean NOT NULL,
    sent_at timestamptz NOT NULL,
    CHECK (message_id IS NOT NULL OR webhook_id IS NOT NULL),
    UNIQUE (tenant_id, provider, account_id, webhook_id),
    UNIQUE (tenant_id, provider, account_id, conversation_id, channel_id, message_id)
);

CREATE INDEX incoming_messages_dialog_idx ON incoming_messages
    (tenant_id, provider, account_id, conversation_id, sent_at DESC, id DESC);
