#!/usr/bin/env bash
# End-to-end test: firmware client (host build) -> teloro-ingest.
# Starts the server, runs the sensor node, kills the server mid-run, restarts
# it, and checks every batch the device created was acknowledged.
# Usage: scripts/e2e.sh <firmware build dir>
set -euo pipefail
BUILD=${1:?firmware build dir}
ROOT=$(cd "$(dirname "$0")/../.." && pwd)
WORK=$(mktemp -d)
trap 'kill $(jobs -p) 2>/dev/null || true; rm -rf "$WORK"' EXIT

(cd "$ROOT/backend" && go build -o "$WORK/" ./cmd/teloro-ingest ./cmd/teloro-license)
"$WORK/teloro-license" keygen -out "$WORK/keys" >/dev/null
TOKEN=$("$WORK/teloro-license" device -key "$WORK/keys/license.key" -device e2e-1 -customer test)
PUB=$(cat "$WORK/keys/license.pub")
PORT=18765

start_server() { TELORO_LICENSE_PUB=$PUB TELORO_ADDR=:$PORT "$WORK/teloro-ingest" >>"$WORK/server.log" 2>&1 & SERVER=$!; sleep 0.5; }

start_server
TELORO_HOST=127.0.0.1 TELORO_PORT=$PORT TELORO_DEVICE=e2e-1 TELORO_TOKEN=$TOKEN \
TELORO_SECONDS=12 TELORO_PERIOD_MS=200 TELORO_STATE_DIR=$WORK \
  "$BUILD/sensor-node" >"$WORK/device.log" 2>&1 &
DEVICE=$!
sleep 3; kill $SERVER; wait $SERVER 2>/dev/null || true
echo "server down for 4s (device keeps measuring and buffering)"
sleep 4; start_server
wait $DEVICE
cat "$WORK/device.log"

STORED=$(grep -c "device=e2e-1" "$WORK/server.log" || true)
ACKED=$(sed -n 's/.*acked=\([0-9]*\).*/\1/p' "$WORK/device.log")
CREATED=$(sed -n 's/.*stored=\([0-9]*\).*/\1/p' "$WORK/device.log")
BUFFERED=$(sed -n 's/.*buffered=\([0-9]*\).*/\1/p' "$WORK/device.log")
FAILS=$(sed -n 's/.*failures=\([0-9]*\).*/\1/p' "$WORK/device.log")
echo "batches created=$CREATED acked=$ACKED server-stored=$STORED still-buffered=$BUFFERED send-failures=$FAILS"
# Each batch must be stored once. The server process restarted, so its
# in-memory dedupe was reset; production dedupe is persistent.
[ "$CREATED" -gt 0 ] && [ "$CREATED" = "$ACKED" ] && [ "$BUFFERED" = 0 ] && [ "$STORED" -ge "$CREATED" ] && [ "$FAILS" -gt 0 ] \
  && echo "E2E PASS: no data lost across a server outage" || { echo "E2E FAIL"; tail -20 "$WORK/server.log"; exit 1; }
