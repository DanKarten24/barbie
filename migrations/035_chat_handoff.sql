-- Operator work outlives the source message and changes of bot mode.
ALTER TABLE dialog_profiles
    ADD COLUMN handoff_trace text NOT NULL DEFAULT '',
    ADD COLUMN handoff_taken boolean NOT NULL DEFAULT false,
    ADD CONSTRAINT handoff_taken_requires_trace CHECK (NOT handoff_taken OR handoff_trace <> '');

UPDATE dialog_profiles p SET handoff_trace=draft_trace
WHERE draft_status='handoff' AND draft_trace<>''
  AND resolved_message_id IS DISTINCT FROM draft_message
  AND draft_message=(SELECT CASE WHEN NOT outgoing THEN id END FROM messages
      WHERE tenant_id=p.tenant_id AND provider=p.provider AND account_id=p.account_id
      AND conversation_id=p.conversation_id ORDER BY sent_at DESC,id DESC LIMIT 1);
