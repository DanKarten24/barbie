CREATE TABLE chat_client_names (
    tenant_id bigint NOT NULL REFERENCES tenants ON DELETE CASCADE,
    account_id text NOT NULL,
    customer_id text NOT NULL CHECK (customer_id NOT IN ('', '0')),
    phone text NOT NULL,
    name text NOT NULL,
    checked_at timestamptz NOT NULL,
    PRIMARY KEY (tenant_id, account_id, customer_id)
);

ALTER TABLE dialog_profiles
    ADD COLUMN manual_phone text NOT NULL DEFAULT '',
    ADD COLUMN manual_phone_by text NOT NULL DEFAULT '',
    ADD COLUMN manual_phone_at timestamptz;
