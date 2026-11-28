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
