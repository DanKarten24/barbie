CREATE TABLE app_alerts (
 id bigserial PRIMARY KEY, tenant_id bigint REFERENCES tenants ON DELETE CASCADE,
 created_at timestamptz NOT NULL DEFAULT now(), component text NOT NULL, detail text NOT NULL,
 location text NOT NULL DEFAULT '', trace text NOT NULL DEFAULT '', result text NOT NULL DEFAULT '',
 model text NOT NULL DEFAULT '', attempt text NOT NULL DEFAULT '', recovered boolean NOT NULL DEFAULT false
);
CREATE INDEX app_alerts_recent ON app_alerts(tenant_id,created_at DESC,id DESC);

-- Keep a compact diagnostic record independent of debug payload retention.
CREATE FUNCTION collect_turn_errors(p pilot_turns) RETURNS void LANGUAGE sql AS $$
 INSERT INTO app_alerts(tenant_id,created_at,component,detail,location,trace,result,model,attempt,recovered)
 SELECT (p).tenant_id,(p).created_at,coalesce(e->>'Component','Сценарий'),coalesce(e->>'Reason',''),
 concat_ws(' · ','Шаг '||ord,'HTTP '||(e->>'HTTPStatus'),(e->>'DurationMS')||' мс'),
 (p).request_id,e->>'Result',coalesce(e->>'Model',''),coalesce(e->>'Attempt',''),coalesce(ok,false)
 FROM (
 SELECT e,ord,bool_or(e->>'Result'='ok') OVER (PARTITION BY e->>'Component',e->>'Model' ORDER BY ord ROWS BETWEEN 1 FOLLOWING AND UNBOUNDED FOLLOWING) ok
 FROM jsonb_array_elements(CASE WHEN jsonb_typeof((p).turn->'Events')='array' THEN (p).turn->'Events' ELSE '[]' END) WITH ORDINALITY a(e,ord)
 ) events WHERE e->>'Result'='error' OR (e->>'Result'<>'ok' AND (e ? 'Model' OR e->>'Component'='YCLIENTS' OR e ? 'Tokens'))
 ORDER BY ord
$$;
CREATE FUNCTION log_turn_errors() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 PERFORM collect_turn_errors(NEW);
 RETURN NEW;
END $$;
CREATE TRIGGER pilot_alerts AFTER INSERT ON pilot_turns FOR EACH ROW EXECUTE FUNCTION log_turn_errors();
SELECT collect_turn_errors(p) FROM pilot_turns p;