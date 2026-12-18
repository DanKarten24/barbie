CREATE TABLE manual_outbox (
  tenant_id bigint NOT NULL REFERENCES tenants ON DELETE CASCADE,
  request_id text NOT NULL,
  login text NOT NULL,
  account_id text NOT NULL,
  conversation_id text NOT NULL,
  head_id bigint NOT NULL,
  channel_id text NOT NULL,
  customer_id text NOT NULL,
  body text NOT NULL,
  filename text NOT NULL,
  media_type text NOT NULL,
  media bytea,
  status text NOT NULL DEFAULT 'pending' CHECK (status IN
    ('pending','cancelled','sending','accepted','failed','unknown','changed')),
  created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
  due_at timestamptz NOT NULL DEFAULT clock_timestamp()+interval '10 seconds',
  PRIMARY KEY (tenant_id,request_id)
);
CREATE UNIQUE INDEX manual_outbox_active ON manual_outbox(tenant_id,account_id,conversation_id)
  WHERE status IN ('pending','sending');
CREATE INDEX manual_outbox_due ON manual_outbox(due_at) WHERE status IN ('pending','sending');
CREATE INDEX manual_outbox_cleanup ON manual_outbox(created_at);
