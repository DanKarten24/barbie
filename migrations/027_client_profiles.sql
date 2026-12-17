CREATE TABLE client_visit_profiles (
    tenant_id bigint NOT NULL REFERENCES tenants ON DELETE CASCADE,
    account_id text NOT NULL,
    customer_id text NOT NULL CHECK (customer_id <> ''),
    binding bytea NOT NULL,
    summary jsonb NOT NULL CHECK (jsonb_typeof(summary) = 'object'),
    visits jsonb NOT NULL CHECK (jsonb_typeof(visits) = 'array'),
    refreshed_at timestamptz NOT NULL,
    reconciled_at timestamptz NOT NULL,
    PRIMARY KEY (tenant_id, account_id, customer_id)
);
