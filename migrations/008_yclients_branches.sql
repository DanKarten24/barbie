CREATE TABLE yclients_branches (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id bigint NOT NULL REFERENCES tenants ON DELETE CASCADE,
    company_id bigint NOT NULL UNIQUE CHECK (company_id > 0),
    timezone text NOT NULL CHECK (timezone <> '')
);
CREATE INDEX yclients_branches_tenant ON yclients_branches (tenant_id, id);

