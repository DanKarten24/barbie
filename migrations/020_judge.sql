ALTER TABLE tenant_llm_settings
    ADD COLUMN judge_model text NOT NULL DEFAULT '',
    ADD COLUMN judge_stages text NOT NULL DEFAULT '';

CREATE TABLE judge_results (
    tenant_id bigint NOT NULL REFERENCES tenants ON DELETE CASCADE,
    trace_id text NOT NULL,
    ordinal integer NOT NULL,
    stage text NOT NULL,
    verdict text NOT NULL CHECK (verdict IN ('pass','fail','uncertain','error')),
    detail text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    PRIMARY KEY (tenant_id, trace_id, ordinal)
);
CREATE INDEX judge_period ON judge_results (tenant_id,created_at);
CREATE INDEX judge_expiry ON judge_results (expires_at) WHERE detail<>'';
