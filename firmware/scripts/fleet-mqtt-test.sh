#!/usr/bin/env bash
# Fleet test over MQTT against teloro-server + PostgreSQL.
#   TELORO_TEST_DB=postgres://... scripts/fleet-mqtt-test.sh <firmware build dir> [devices] [scenario]
# Scenarios:
#   outage  - telemetry over MQTT; the server process is killed at t=20s and
#             restarted 15 s later. Every batch the devices created must be in
#             PostgreSQL exactly once, with nothing left buffered.
#   ota     - bulk OTA with a server restart in the middle of the rollout;
#             campaign progress is restored from the database and completes.
# The database named by TELORO_TEST_DB is wiped first.
set -euo pipefail
BUILD=${1:?firmware build dir}
N=${2:-500}
SCENARIO=${3:-outage}
DB=${TELORO_TEST_DB:?set TELORO_TEST_DB}
ROOT=$(cd "$(dirname "$0")/../.." && pwd)
W=$(mktemp -d)
trap 'kill $(jobs -p) 2>/dev/null || true; rm -rf "$W"' EXIT
PORT=18791 MQTT=18831
ulimit -n 8192 2>/dev/null || true

(cd "$ROOT/backend" && go build -o "$W/" ./cmd/teloro-server ./cmd/teloro-license ./cmd/teloro-fwsign)
"$W/teloro-license" keygen -out "$W/lic" >/dev/null
"$W/teloro-license" fleet -key "$W/lic/license.key" -n "$N" > "$W/tokens.csv"
cut -d, -f1 "$W/tokens.csv" > "$W/devices.txt"
"$W/teloro-fwsign" keygen -out "$W/fw" 2>/dev/null
head -c 65536 /dev/urandom > "$W/app-2.4.0.bin"
"$W/teloro-fwsign" sign -key "$W/fw/fw.key" -image "$W/app-2.4.0.bin" -version 2.4.0 > "$W/app-2.4.0.json"

psql -q "$DB" -c 'DROP SCHEMA public CASCADE; CREATE SCHEMA public;' >/dev/null 2>&1
q() { psql -tAq "$DB" -c "$1"; }

export TELORO_LICENSE_PUB=$(cat "$W/lic/license.pub") TELORO_DB_URL="$DB" TELORO_ADDR=:$PORT TELORO_MQTT_ADDR=:$MQTT
start_server() {
  "$W/teloro-server" >>"$W/server.log" 2>&1 & SERVER=$!
  for _ in $(seq 1 50); do curl -sf localhost:$PORT/healthz >/dev/null && return; sleep 0.2; done
  echo "server did not start"; cat "$W/server.log"; exit 1
}
restart_server() {
  kill $SERVER; wait $SERVER 2>/dev/null || true
  echo ">>> server DOWN at t=${1}s for ${2}s"
  sleep "$2"; start_server; echo ">>> server UP again"
}
export SIM_PORT=$PORT SIM_MQTT_PORT=$MQTT SIM_TRANSPORT=mqtt
# The simulator is single-threaded and waits for each ack, so the fleet is
# split across SIM_PROCS processes to keep every device on its sample rate.
PROCS=${SIM_PROCS:-4}
split -n l/$PROCS -d "$W/tokens.csv" "$W/part."
run_sims() {
  SIMS=()
  for f in "$W"/part.*; do "$BUILD/fleet-sim" "$f" "$W/fw/fw.pub.hex" > "$f.log" & SIMS+=($!); done
}
wait_sims() { for p in "${SIMS[@]}"; do wait $p; done; cat "$W"/part.*.log > "$W/sim.log"; }
sum() { sed -n "s/.*$1=\([0-9]*\).*/\1/p" "$W/sim.log" | paste -sd+ | bc; }

if [ "$SCENARIO" = outage ]; then
  start_server
  SIM_SECONDS=60 SIM_OTA_CHECK_MS=600000 run_sims
  sleep 20; restart_server 20 15
  wait_sims
  grep RESULT "$W/sim.log"
  STORED=$(q 'SELECT count(*) FROM batches')
  READINGS=$(q 'SELECT count(*) FROM readings')
  SAMPLES=$(q 'SELECT coalesce(sum(samples),0) FROM batches')
  CREATED=$(sum batches_created)
  LEFT=$(sum still_buffered)
  echo "PostgreSQL: $STORED batches, $READINGS readings (batches declare $SAMPLES); devices created $CREATED; still buffered $LEFT"
  [ "$STORED" = "$CREATED" ] && [ "$LEFT" = 0 ] && [ "$READINGS" = "$SAMPLES" ] \
    && echo "PASS: no data lost or duplicated across the server restart" || { echo FAIL; tail -20 "$W/server.log"; exit 1; }
else
  export TELORO_OTA_MANIFEST="$W/app-2.4.0.json" TELORO_OTA_IMAGE="$W/app-2.4.0.bin" \
         TELORO_OTA_DEVICES="$W/devices.txt" TELORO_OTA_CANARY=5 TELORO_OTA_MAXFAIL=0.1
  start_server
  SIM_SECONDS=${SIM_SECONDS:-90} SIM_OTA_CHECK_MS=3000 SIM_BAD_IMAGE_PCT=${SIM_BAD_IMAGE_PCT:-2} run_sims
  TOK=$(head -1 "$W/tokens.csv" | cut -d, -f2)
  RESTARTED=0
  for i in $(seq 1 30); do
    sleep 3
    P=$(curl -s -H "Authorization: Bearer $TOK" localhost:$PORT/v1/ota/progress || true)
    echo "t=$((i*3))s campaign: $P"
    echo "$P" | grep -q '"state":"completed"' && break
    if [ $RESTARTED = 0 ] && [ "$(q "SELECT count(*) FROM campaign_devices WHERE status='installed'")" -gt 100 ]; then
      restart_server $((i*3)) 5; RESTARTED=1
      grep 'restored' "$W/server.log" | tail -1
    fi
  done
  wait_sims
  grep RESULT "$W/sim.log"
  [ $RESTARTED = 1 ] || { echo "FAIL: restart never happened"; exit 1; }
  grep -q '"state":"completed"' <<<"$P" && echo "PASS: campaign completed across a server restart" || { echo "FAIL"; exit 1; }
fi
