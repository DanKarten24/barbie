ALTER TABLE dialog_profiles
    ADD COLUMN umnico_customer_id text NOT NULL DEFAULT '',
    ADD COLUMN umnico_phone text NOT NULL DEFAULT '',
    ADD COLUMN phone text NOT NULL DEFAULT '',
    ADD COLUMN phone_source text NOT NULL DEFAULT '' CHECK (phone_source IN ('', 'umnico', 'confirmed')),
    ADD COLUMN phone_updated_at timestamptz,
    ADD COLUMN phone_confirmed_at timestamptz;

CREATE INDEX dialog_confirmed_phone_idx
    ON dialog_profiles (tenant_id, provider, account_id, umnico_customer_id, phone_confirmed_at DESC)
    WHERE phone_confirmed_at IS NOT NULL AND umnico_customer_id <> '';

CREATE TABLE umnico_client_links (
    tenant_id bigint NOT NULL REFERENCES tenants ON DELETE CASCADE,
    account_id text NOT NULL,
    customer_id text NOT NULL CHECK (customer_id <> ''),
    company_id bigint NOT NULL,
    client_id bigint NOT NULL,
    confirmed_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_id, account_id, customer_id, company_id)
);
