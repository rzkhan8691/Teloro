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
| `backend/cmd/teloro-ingest` | Ingestion service; devices authenticate with their activation token |
| `backend/cmd/teloro-license` | Key generation and token issuing CLI |
| `backend/cmd/teloro-fwsign` | Firmware signing key and image signing (ECDSA P-256) |
| `firmware/` | Device SDK, reference-board port, examples; see [firmware/README.md](firmware/README.md) |
| `deploy/docker-compose.yml` | Local stack: MQTT broker, NATS, TimescaleDB, InfluxDB, ingest |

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

Firmware SDK tests:

```sh
cmake -S firmware -B build && cmake --build build && ctest --test-dir build
firmware/scripts/e2e.sh build   # device <-> server with an outage
```

## Status

Phase 1 foundations. Next: MQTT ingestion via the broker and NATS JetStream,
Postgres-backed dedupe and device registry, persistent outboxes for webhooks
and InfluxDB, the console (React + TypeScript), and the board ports (RTL8721DM
reference board, ESP32) with signed A/B OTA.
