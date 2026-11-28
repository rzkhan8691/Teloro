# Teloro (working name)

An IoT monitoring platform: device firmware SDK, cloud ingestion, webhooks,
InfluxDB forwarding, bulk OTA updates, and 5-year device activation licensing.
Plan: [Architecture and Plan](https://claude.ai/artifact/DBbHnV64XDcKSUx6ijZL9o).

## Repository layout

| Path | What it is |
|---|---|
| `backend/internal/telemetry` | Device data model: batches of named variables (`n`) with number, bool or text values |
| `backend/internal/ingest` | Telemetry endpoint with ack-after-store and duplicate suppression (no data loss) |
| `backend/internal/dedupe` | Per-device sequence tracking so retries are stored exactly once |
| `backend/internal/influx` | Forwarder to a customer's InfluxDB (line protocol, v2 write API) |
| `backend/internal/webhook` | Signed (HMAC-SHA256) webhook delivery with retry and backoff |
| `backend/internal/ota` | OTA campaigns: canary wave, waves, auto-pause on failures, progress |
| `backend/internal/license` | Ed25519 activation tokens (5-year device, platform licenses), offline verifiable |
| `backend/internal/pgstore` | PostgreSQL storage: registry, exactly-once batches, monthly-partitioned readings, OTA campaign state |
| `backend/internal/mqttgw` | Embedded MQTT gateway: activation-token login, per-device topics, ack after the database write |
| `backend/internal/live` | Feeds the console from real device traffic (rebuilt from PostgreSQL on start) |
| `backend/cmd/teloro-server` | Production service: MQTT + HTTPS ingest, OTA, console API, backed by PostgreSQL |
| `backend/cmd/teloro-ingest` | Database-free ingest server for local dev and the HTTP fleet tests |
| `backend/cmd/teloro-license` | Key generation and token issuing CLI |
| `backend/cmd/teloro-fwsign` | Firmware signing key and image signing (ECDSA P-256) |
| `firmware/` | Device SDK, reference-board port, examples; see [firmware/README.md](firmware/README.md) |
| `deploy/docker-compose.yml` | Local stack: PostgreSQL, InfluxDB, teloro-server |

## Quick start

```sh
cd backend
go test ./...
go build -o bin/ ./cmd/...
./bin/teloro-license keygen -out keys
TOKEN=$(./bin/teloro-license device -key keys/license.key -device dev-1 -customer acme)
TELORO_LICENSE_PUB=$(cat keys/license.pub) ./bin/teloro-ingest &
curl -H "Authorization: Bearer $TOKEN" \
  -d '{"d":"dev-1","s":1,"m":[{"n":"temperature","v":21.5,"t":"2026-11-28T10:00:00Z"}]}' \
  localhost:8080/v1/telemetry
# -> {"ack":1,"wm":1}
```

Full server with MQTT and PostgreSQL:

```sh
TELORO_LICENSE_PUB=$(cat keys/license.pub) TELORO_DB_URL=postgres://teloro@localhost:5432/teloro ./bin/teloro-server
# MQTT on :1883 (username = device ID, password = activation token)
#   publish  teloro/v1/{id}/telemetry   batch JSON, QoS 1
#   receive  teloro/v1/{id}/ack         {"ack":N} once stored in PostgreSQL
# HTTP on :8080: /v1/telemetry, /v1/ota/*, console API /api/*
```

Firmware SDK tests:

```sh
cmake -S firmware -B build && cmake --build build && ctest --test-dir build
firmware/scripts/e2e.sh build   # device <-> server with an outage
TELORO_TEST_DB=postgres://... firmware/scripts/fleet-mqtt-test.sh build 500 outage   # 500 devices over MQTT, server restart
```

## Status

Done: firmware SDK with HTTP and MQTT uplinks, signed A/B OTA, 500-device
simulator, MQTT gateway, PostgreSQL storage, OTA campaigns that survive a
restart, console. Next: a durable outbox for InfluxDB and webhook fan-out,
console sign-in and roles, Terraform for AWS, and bring-up on the boards.
