ALTER TABLE messaging_webhooks ADD COLUMN sender_id bigint NOT NULL DEFAULT 0;
ALTER TABLE manual_outbox ADD COLUMN sender_id bigint NOT NULL DEFAULT 0,
 ADD COLUMN draft_token text NOT NULL DEFAULT '',
 ADD COLUMN failure text NOT NULL DEFAULT '';
