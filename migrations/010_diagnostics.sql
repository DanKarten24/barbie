CREATE TABLE diagnostics_config (
    id boolean PRIMARY KEY CHECK (id),
    detailed boolean NOT NULL
);
CREATE TABLE diagnostics_changes (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id bigint NOT NULL,
    login text NOT NULL,
    detailed boolean NOT NULL,
    changed_at timestamptz NOT NULL DEFAULT now()
);

