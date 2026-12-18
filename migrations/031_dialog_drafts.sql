ALTER TABLE tenants
    ADD COLUMN draft_started_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    ADD COLUMN draft_delay_minutes integer CHECK (draft_delay_minutes IN (0,1,2,5,10));

-- One durable slot per conversation. A generation token fences late completions.
ALTER TABLE dialog_profiles
    ADD COLUMN draft_message bigint,
    ADD COLUMN draft_status text NOT NULL DEFAULT '' CHECK (draft_status IN ('','queued','running','ready','silent','handoff','failed','rejected')),
    ADD COLUMN draft_due timestamptz,
    ADD COLUMN draft_expires timestamptz,
    ADD COLUMN draft_token text NOT NULL DEFAULT '',
    ADD COLUMN draft_lease timestamptz,
    ADD COLUMN draft_trace text NOT NULL DEFAULT '',
    ADD COLUMN draft_attempts integer NOT NULL DEFAULT 0;
CREATE INDEX draft_due_idx ON dialog_profiles (draft_due)
    WHERE draft_status IN ('queued','running');

CREATE FUNCTION invalidate_draft() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.resolved_message_id IS DISTINCT FROM OLD.resolved_message_id
       OR (NEW.hints_override IS DISTINCT FROM OLD.hints_override
           AND NOT (NEW.draft_status='handoff' AND OLD.draft_status='running'))
       OR NEW.umnico_customer_id IS DISTINCT FROM OLD.umnico_customer_id AND OLD.umnico_customer_id <> ''
       OR NEW.umnico_phone IS DISTINCT FROM OLD.umnico_phone AND OLD.umnico_phone <> '' THEN
        NEW.draft_status := '';
        NEW.draft_token := '';
        NEW.draft_trace := '';
    END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER invalidate_chat_draft BEFORE UPDATE ON dialog_profiles
    FOR EACH ROW WHEN (OLD.draft_status <> '') EXECUTE FUNCTION invalidate_draft();

CREATE FUNCTION change_draft_mode() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.dialog_bot_enabled IS DISTINCT FROM OLD.dialog_bot_enabled
       OR NEW.dialog_hints IS DISTINCT FROM OLD.dialog_hints THEN
        UPDATE dialog_profiles SET draft_status='',draft_token='',draft_trace=''
        WHERE tenant_id=NEW.id AND draft_status<>'' AND (NOT NEW.dialog_bot_enabled OR hints_override IS NULL);
        IF NEW.dialog_bot_enabled AND NOT OLD.dialog_bot_enabled THEN
            NEW.draft_started_at := clock_timestamp();
        END IF;
    END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER change_draft_mode BEFORE UPDATE OF dialog_bot_enabled,dialog_hints ON tenants
    FOR EACH ROW EXECUTE FUNCTION change_draft_mode();

-- A provider edit can change the input without changing its local ID.
CREATE FUNCTION invalidate_edited_draft() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    UPDATE dialog_profiles SET draft_status='',draft_token='',draft_trace=''
    WHERE tenant_id=NEW.tenant_id AND provider=NEW.provider AND account_id=NEW.account_id
      AND conversation_id=NEW.conversation_id AND draft_message=NEW.id AND draft_status<>'';
    RETURN NEW;
END $$;
CREATE TRIGGER invalidate_edited_draft AFTER UPDATE ON messages FOR EACH ROW
    WHEN ((OLD.body,OLD.has_attachments,OLD.outgoing) IS DISTINCT FROM (NEW.body,NEW.has_attachments,NEW.outgoing))
    EXECUTE FUNCTION invalidate_edited_draft();
