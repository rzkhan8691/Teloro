-- Teloro schema. Idempotent: safe to run on every start.
CREATE TABLE IF NOT EXISTS devices (
    id          text PRIMARY KEY,
    customer    text NOT NULL DEFAULT '',
    grp         text NOT NULL DEFAULT '',
    name        text NOT NULL DEFAULT '',
    site        text NOT NULL DEFAULT '',
    board       text NOT NULL DEFAULT '',
    firmware    text NOT NULL DEFAULT '',
    activation_expires timestamptz,
    last_seen   timestamptz,
    created_at  timestamptz NOT NULL DEFAULT now()
);
-- Removed devices keep their row (and all their readings) for history and
-- export; they are hidden from the fleet and their activations are revoked.
ALTER TABLE devices ADD COLUMN IF NOT EXISTS decommissioned_at timestamptz;
ALTER TABLE devices ADD COLUMN IF NOT EXISTS decommissioned_by text NOT NULL DEFAULT '';

-- One row per accepted batch: the primary key makes ingestion idempotent
-- across restarts and across server instances.
CREATE TABLE IF NOT EXISTS batches (
    device_id   text   NOT NULL,
    seq         bigint NOT NULL,
    samples     int    NOT NULL,
    received_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (device_id, seq)
);

-- Time series, partitioned by month (partitions created by the server).
CREATE TABLE IF NOT EXISTS readings (
    device_id text NOT NULL,
    name      text NOT NULL,
    t         timestamptz NOT NULL,
    num       double precision,
    bool      boolean,
    txt       text,
    seq       bigint NOT NULL
) PARTITION BY RANGE (t);
CREATE TABLE IF NOT EXISTS readings_default PARTITION OF readings DEFAULT;
CREATE INDEX IF NOT EXISTS readings_device_name_t ON readings (device_id, name, t DESC);

-- Latest value per variable for fast dashboards.
CREATE TABLE IF NOT EXISTS latest (
    device_id text NOT NULL,
    name      text NOT NULL,
    t         timestamptz NOT NULL,
    num       double precision,
    bool      boolean,
    txt       text,
    PRIMARY KEY (device_id, name)
);

CREATE TABLE IF NOT EXISTS events (
    id        bigserial PRIMARY KEY,
    at        timestamptz NOT NULL DEFAULT now(),
    device_id text,
    customer  text,
    name      text NOT NULL,
    data      text NOT NULL DEFAULT '',
    level     text NOT NULL DEFAULT 'info'
);
CREATE INDEX IF NOT EXISTS events_at ON events (at DESC);
CREATE INDEX IF NOT EXISTS events_device_at ON events (device_id, at DESC);

CREATE TABLE IF NOT EXISTS campaigns (
    id          text PRIMARY KEY,
    version     text NOT NULL,
    plan        jsonb NOT NULL,
    devices     text[] NOT NULL,
    manifest    jsonb NOT NULL,
    image       bytea NOT NULL,
    active      boolean NOT NULL DEFAULT true,
    created_at  timestamptz NOT NULL DEFAULT now()
);

ALTER TABLE campaigns ADD COLUMN IF NOT EXISTS state text NOT NULL DEFAULT 'running';

CREATE TABLE IF NOT EXISTS campaign_devices (
    campaign_id text NOT NULL REFERENCES campaigns(id),
    device_id   text NOT NULL,
    status      text NOT NULL,
    updated_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (campaign_id, device_id)
);

-- ---- Integrations: customer webhooks and InfluxDB links ----
CREATE TABLE IF NOT EXISTS integrations (
    id         text PRIMARY KEY,
    customer   text NOT NULL DEFAULT '',   -- '' = all customers (platform-level)
    kind       text NOT NULL,              -- webhook | influxdb
    name       text NOT NULL,
    url        text NOT NULL,
    events     text NOT NULL DEFAULT '*',  -- webhook event filter, e.g. "alert.*,device.offline"
    org        text NOT NULL DEFAULT '',
    bucket     text NOT NULL DEFAULT '',
    secret     text NOT NULL DEFAULT '',   -- webhook signing secret or InfluxDB token
    enabled    boolean NOT NULL DEFAULT true,
    created_by text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now()
);

-- Durable delivery outbox. Rows are written in the same transaction as the
-- data they carry, so a delivery is never lost if a destination is down
-- or the server restarts; workers retry with backoff.
CREATE TABLE IF NOT EXISTS deliveries (
    id             bigserial PRIMARY KEY,
    integration_id text NOT NULL REFERENCES integrations(id) ON DELETE CASCADE,
    event          text NOT NULL,
    payload        bytea NOT NULL,
    status         text NOT NULL DEFAULT 'pending',   -- pending | done | dead
    attempts       int NOT NULL DEFAULT 0,
    next_at        timestamptz NOT NULL DEFAULT now(),
    last_code      int NOT NULL DEFAULT 0,
    last_error     text NOT NULL DEFAULT '',
    created_at     timestamptz NOT NULL DEFAULT now(),
    done_at        timestamptz
);
CREATE INDEX IF NOT EXISTS deliveries_pending ON deliveries (next_at) WHERE status = 'pending';
CREATE INDEX IF NOT EXISTS deliveries_integration ON deliveries (integration_id, id DESC);

-- ---- Alert rules and alerts ----
CREATE TABLE IF NOT EXISTS rules (
    id          text PRIMARY KEY,
    customer    text NOT NULL DEFAULT '',
    name        text NOT NULL,
    kind        text NOT NULL,                 -- threshold | offline
    variable    text NOT NULL DEFAULT '',
    op          text NOT NULL DEFAULT '>',
    threshold   double precision NOT NULL DEFAULT 0,
    for_seconds int NOT NULL DEFAULT 0,        -- condition must hold this long
    devices     text NOT NULL DEFAULT '*',     -- device ID filter, e.g. "pump-*"
    severity    text NOT NULL DEFAULT 'warn',  -- info | warn | critical
    enabled     boolean NOT NULL DEFAULT true,
    created_by  text NOT NULL DEFAULT '',
    created_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS alerts (
    id          bigserial PRIMARY KEY,
    rule_id     text NOT NULL REFERENCES rules(id) ON DELETE CASCADE,
    device_id   text NOT NULL,
    customer    text NOT NULL DEFAULT '',
    severity    text NOT NULL,
    message     text NOT NULL,
    value       double precision,
    state       text NOT NULL DEFAULT 'firing',   -- firing | resolved
    started_at  timestamptz NOT NULL DEFAULT now(),
    resolved_at timestamptz,
    acked_by    text NOT NULL DEFAULT '',
    acked_at    timestamptz
);
CREATE UNIQUE INDEX IF NOT EXISTS alerts_one_firing ON alerts (rule_id, device_id) WHERE state = 'firing';
CREATE INDEX IF NOT EXISTS alerts_started ON alerts (started_at DESC);

-- ---- Customer accounts, users and sessions ----
CREATE TABLE IF NOT EXISTS customers (
    id         text PRIMARY KEY,
    name       text NOT NULL,
    contact    text NOT NULL DEFAULT '',
    status     text NOT NULL DEFAULT 'active',   -- active | suspended
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS users (
    id            text PRIMARY KEY,
    email         text NOT NULL,
    name          text NOT NULL DEFAULT '',
    password_hash text NOT NULL,
    role          text NOT NULL,                -- admin | operator | viewer
    customer      text NOT NULL DEFAULT '',     -- '' = Teloro platform staff
    disabled      boolean NOT NULL DEFAULT false,
    created_at    timestamptz NOT NULL DEFAULT now(),
    last_login    timestamptz
);
CREATE UNIQUE INDEX IF NOT EXISTS users_email ON users (lower(email));

CREATE TABLE IF NOT EXISTS sessions (
    token_hash bytea PRIMARY KEY,
    user_id    text NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    expires_at timestamptz NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS audit_log (
    id       bigserial PRIMARY KEY,
    at       timestamptz NOT NULL DEFAULT now(),
    actor    text NOT NULL,
    customer text NOT NULL DEFAULT '',
    action   text NOT NULL,
    target   text NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS audit_at ON audit_log (at DESC);

-- ---- Licensing: issued device activations ----
CREATE TABLE IF NOT EXISTS activations (
    token_id   text PRIMARY KEY,               -- jti in the activation token
    device_id  text NOT NULL,
    customer   text NOT NULL,
    plan       text NOT NULL DEFAULT 'standard',
    issued_at  timestamptz NOT NULL,
    expires_at timestamptz NOT NULL,
    issued_by  text NOT NULL DEFAULT '',
    revoked_at timestamptz,
    revoked_by text NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS activations_device ON activations (device_id);
CREATE INDEX IF NOT EXISTS activations_customer ON activations (customer, issued_at);

-- ---- Billing: yearly subscription per customer, invoices ----
CREATE TABLE IF NOT EXISTS subscriptions (
    customer         text PRIMARY KEY,
    plan             text NOT NULL,
    currency         text NOT NULL DEFAULT 'USD',
    device_year_cents bigint NOT NULL,          -- yearly platform fee per active device
    activation_cents  bigint NOT NULL,          -- prepaid 5-year activation per new device
    period_start     date NOT NULL,             -- anniversary of the yearly term
    status           text NOT NULL DEFAULT 'active',  -- active | cancelled
    updated_at       timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS invoices (
    id           text PRIMARY KEY,
    number       text NOT NULL UNIQUE,
    customer     text NOT NULL,
    period_start date NOT NULL,
    period_end   date NOT NULL,
    currency     text NOT NULL,
    lines        jsonb NOT NULL,
    total_cents  bigint NOT NULL,
    status       text NOT NULL DEFAULT 'draft',  -- draft | issued | paid | void
    created_at   timestamptz NOT NULL DEFAULT now(),
    issued_at    timestamptz,
    due_at       timestamptz,
    paid_at      timestamptz
);
CREATE UNIQUE INDEX IF NOT EXISTS invoices_one_per_period ON invoices (customer, period_start) WHERE status <> 'void';
CREATE SEQUENCE IF NOT EXISTS invoice_number START 1001;
