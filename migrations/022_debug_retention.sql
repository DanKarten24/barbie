-- Extend only unexpired records. Keep each check aligned with its trace.
UPDATE bot_debug_traces
SET expires_at = (turn->>'CreatedAt')::timestamptz + interval '168 hours'
WHERE expires_at > now() AND turn->>'CreatedAt' IS NOT NULL;

UPDATE judge_results AS j
SET expires_at = COALESCE(
    (SELECT d.expires_at FROM bot_debug_traces d
     WHERE d.tenant_id = j.tenant_id AND d.trace_id = j.trace_id),
    j.created_at + interval '168 hours')
WHERE j.expires_at > now() AND (detail <> '' OR cardinality(requests) > 0);

UPDATE pilot_turn_debug AS d
SET expires_at = t.created_at + interval '168 hours'
FROM pilot_turns AS t
WHERE (d.tenant_id, d.login, d.conversation_id, d.version) =
      (t.tenant_id, t.login, t.conversation_id, t.version)
  AND d.expires_at > now();
