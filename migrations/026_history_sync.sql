ALTER TABLE dialog_profiles
    ADD COLUMN history_synced_at timestamptz,
    ADD COLUMN history_full_at timestamptz,
    ADD COLUMN history_check_at timestamptz NOT NULL DEFAULT now(),
    ADD COLUMN history_sources jsonb NOT NULL DEFAULT '{}';
CREATE INDEX dialog_history_sync_due ON dialog_profiles(history_check_at)
    WHERE provider = 'umnico';

INSERT INTO dialog_profiles (tenant_id, provider, account_id, conversation_id)
SELECT DISTINCT tenant_id, provider, account_id, conversation_id
FROM messages WHERE provider = 'umnico'
ON CONFLICT DO NOTHING;
