ALTER TABLE app_alerts ADD COLUMN important boolean NOT NULL DEFAULT false;
CREATE INDEX important_recent ON app_alerts(tenant_id,id DESC) WHERE important;
CREATE INDEX log_trace ON app_alerts(tenant_id,trace);
CREATE TABLE alert_reads (
 tenant_id bigint NOT NULL REFERENCES tenants ON DELETE CASCADE,
 login text NOT NULL, log_id bigint NOT NULL REFERENCES app_alerts ON DELETE CASCADE,
 PRIMARY KEY(tenant_id,login,log_id)
);
UPDATE app_alerts SET trace=substring(detail from 'Trace ID ([a-f0-9]{32})$'),
 detail=regexp_replace(detail,' · Trace ID [a-f0-9]{32}$','')
 WHERE trace='' AND detail ~ ' · Trace ID [a-f0-9]{32}$';

CREATE OR REPLACE FUNCTION collect_turn_errors(p pilot_turns) RETURNS void LANGUAGE sql AS $$
 INSERT INTO app_alerts(tenant_id,created_at,component,detail,location,trace,result,model,attempt,recovered,important)
 SELECT (p).tenant_id,(p).created_at,coalesce(e->>'Component','Сценарий'),coalesce(e->>'Reason',''),
 concat_ws(' · ','Шаг '||ord,'HTTP '||(e->>'HTTPStatus'),(e->>'DurationMS')||' мс'),
 (p).request_id,e->>'Result',coalesce(e->>'Model',''),coalesce(e->>'Attempt',''),coalesce(ok,false),coalesce(e->>'Exhausted'='true',false)
 FROM (
 SELECT e,ord,bool_or(e->>'Result'='ok') OVER (PARTITION BY e->>'Component',e->>'Model' ORDER BY ord ROWS BETWEEN 1 FOLLOWING AND UNBOUNDED FOLLOWING) ok
 FROM jsonb_array_elements(CASE WHEN jsonb_typeof((p).turn->'Events')='array' THEN (p).turn->'Events' ELSE '[]' END) WITH ORDINALITY a(e,ord)
 ) events WHERE NOT (e ? 'LogID') AND (e->>'Result'='error' OR (e->>'Result'<>'ok' AND (e ? 'Model' OR e->>'Component'='YCLIENTS' OR e ? 'Tokens'))
 ) ORDER BY ord
$$;
