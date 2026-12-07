CREATE TABLE dialog_profiles (
    tenant_id bigint NOT NULL REFERENCES tenants ON DELETE CASCADE,
    provider text NOT NULL,
    account_id text NOT NULL,
    conversation_id text NOT NULL,
    display_name text NOT NULL DEFAULT '',
    avatar_url text NOT NULL DEFAULT '',
    source_type text NOT NULL DEFAULT '',
    next_refresh_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_id, provider, account_id, conversation_id)
);

CREATE INDEX dialog_profiles_refresh_idx ON dialog_profiles (next_refresh_at);

INSERT INTO dialog_profiles (tenant_id, provider, account_id, conversation_id)
SELECT DISTINCT tenant_id, provider, account_id, conversation_id FROM incoming_messages;
