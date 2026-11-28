#!/usr/bin/env bash
# 500-device fleet test against a real teloro-ingest server.
#   scripts/fleet-test.sh <firmware build dir> [devices] [scenario]
# Scenarios:
#   outage  - telemetry for all devices, server killed for 15 s mid-run;
#             checks every batch created was stored (no loss)
#   ota     - bulk OTA of a signed image to every device with canary wave;
#             2% of units get a crashing image and must roll back
set -euo pipefail
BUILD=${1:?firmware build dir}
N=${2:-500}
SCENARIO=${3:-outage}
ROOT=$(cd "$(dirname "$0")/../.." && pwd)
W=$(mktemp -d)
trap 'kill $(jobs -p) 2>/dev/null || true; rm -rf "$W"' EXIT
PORT=18790

(cd "$ROOT/backend" && go build -o "$W/" ./cmd/teloro-ingest ./cmd/teloro-license ./cmd/teloro-fwsign)
"$W/teloro-license" keygen -out "$W/lic" >/dev/null
"$W/teloro-license" fleet -key "$W/lic/license.key" -n "$N" > "$W/tokens.csv"
cut -d, -f1 "$W/tokens.csv" > "$W/devices.txt"
"$W/teloro-fwsign" keygen -out "$W/fw" 2>/dev/null
head -c 65536 /dev/urandom > "$W/app-2.4.0.bin"
"$W/teloro-fwsign" sign -key "$W/fw/fw.key" -image "$W/app-2.4.0.bin" -version 2.4.0 > "$W/app-2.4.0.json"

export TELORO_LICENSE_PUB=$(cat "$W/lic/license.pub") TELORO_ADDR=:$PORT
start_server() { "$W/teloro-ingest" >>"$W/server.log" 2>&1 & SERVER=$!; sleep 0.7; }
export SIM_PORT=$PORT

if [ "$SCENARIO" = outage ]; then
  start_server
  SIM_SECONDS=60 SIM_OTA_CHECK_MS=600000 "$BUILD/fleet-sim" "$W/tokens.csv" "$W/fw/fw.pub.hex" > "$W/sim.log" &
  SIM=$!
  sleep 20; kill $SERVER; wait $SERVER 2>/dev/null || true
  echo ">>> server DOWN at t=20s for 15s"
  sleep 15; start_server; echo ">>> server UP again"
  wait $SIM
  cat "$W/sim.log"
  UNIQUE=$(grep -o 'device=[^ ]* seq=[0-9]*' "$W/server.log" | sort -u | wc -l)
  CREATED=$(sed -n 's/.*batches_created=\([0-9]*\).*/\1/p' "$W/sim.log")
  LEFT=$(sed -n 's/.*still_buffered=\([0-9]*\).*/\1/p' "$W/sim.log")
  echo "server stored $UNIQUE unique batches; devices created $CREATED; still buffered on devices $LEFT"
  [ "$UNIQUE" = "$CREATED" ] && [ "$LEFT" = 0 ] && echo "PASS: no data lost across the outage" || { echo FAIL; exit 1; }
else
  export TELORO_OTA_MANIFEST="$W/app-2.4.0.json" TELORO_OTA_IMAGE="$W/app-2.4.0.bin" \
         TELORO_OTA_DEVICES="$W/devices.txt" TELORO_OTA_CANARY=5 TELORO_OTA_MAXFAIL=0.1
  EXPECT=${EXPECT_STATE:-completed}   # set EXPECT_STATE=paused with a high SIM_BAD_IMAGE_PCT
  start_server
  SIM_SECONDS=${SIM_SECONDS:-90} SIM_OTA_CHECK_MS=3000 SIM_BAD_IMAGE_PCT=${SIM_BAD_IMAGE_PCT:-2} \
    "$BUILD/fleet-sim" "$W/tokens.csv" "$W/fw/fw.pub.hex" > "$W/sim.log" &
  SIM=$!
  for i in $(seq 1 30); do
    sleep 3
    P=$(curl -s -H "Authorization: Bearer $(head -1 "$W/tokens.csv" | cut -d, -f2)" localhost:$PORT/v1/ota/progress || true)
    echo "t=$((i*3))s campaign: $P"
    echo "$P" | grep -q "\"state\":\"$EXPECT\"" && break
  done
  wait $SIM
  grep RESULT "$W/sim.log"
  grep -q "\"state\":\"$EXPECT\"" <<<"$P" && echo "PASS: campaign $EXPECT" || { echo "FAIL: campaign not $EXPECT"; exit 1; }
fi
