-- Earlier history, including later imports, stays outside the live queue.
ALTER TABLE tenants ADD COLUMN queue_started_at timestamptz NOT NULL DEFAULT now();
ALTER TABLE dialog_profiles
    ADD COLUMN read_message_id bigint,
    ADD COLUMN resolved_message_id bigint;
