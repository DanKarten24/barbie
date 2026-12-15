CREATE TABLE service_popularity_sync (
 tenant_id bigint NOT NULL REFERENCES tenants ON DELETE CASCADE,
 branch_id bigint NOT NULL REFERENCES yclients_branches ON DELETE CASCADE,
 branch_name text NOT NULL DEFAULT '',
 through_day date,
 updated_at timestamptz,
 retry_at timestamptz,
 started_at timestamptz,
 requested_at timestamptz,
 PRIMARY KEY (tenant_id,branch_id)
);

CREATE TABLE service_popularity_daily (
 tenant_id bigint NOT NULL,
 branch_id bigint NOT NULL,
 day date NOT NULL,
 service_id bigint NOT NULL,
 title text NOT NULL,
 bookings integer NOT NULL,
 attended integer NOT NULL,
 missed integer NOT NULL,
 confirmed integer NOT NULL,
 deleted integer NOT NULL,
 online integer NOT NULL,
 price_total numeric NOT NULL,
 PRIMARY KEY (tenant_id,branch_id,day,service_id),
 FOREIGN KEY (tenant_id,branch_id) REFERENCES service_popularity_sync ON DELETE CASCADE
);

CREATE VIEW service_popularity AS
 SELECT tenant_id,branch_id,service_id,(array_agg(title ORDER BY day DESC))[1] AS title,
 sum(bookings)::bigint AS bookings,sum(attended)::bigint AS attended,sum(missed)::bigint AS missed,
 sum(confirmed)::bigint AS confirmed,sum(deleted)::bigint AS deleted,sum(online)::bigint AS online,
 sum(price_total) AS price_total
 FROM service_popularity_daily GROUP BY tenant_id,branch_id,service_id;
