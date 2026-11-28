# Teloro firmware

| Path | What it is |
|---|---|
| `core/` | Portable SDK (C++17, no heap, no exceptions): store-and-forward outbox, sample encoding, HTTP uplink, client, OTA updater |
| `ports/posix/` | Host port: tests, simulator, CI |
| `ports/rtl8721dm/` | Reference board port (Realtek Ameba-D SDK) |
| `examples/sensor-node/` | Example device publishing temperature, flow and pump status |
| `examples/ota-verify/` | Runs a signed image through the device OTA checks |
| `scripts/e2e.sh` | Device to server test with a server outage in the middle |
| `examples/fleet-sim/` | Runs hundreds of virtual devices on the real SDK code (RAM flash, simulated reboots) |
| `scripts/fleet-test.sh` | 500-device scenarios: `outage` (no data loss) and `ota` (bulk update, rollbacks, auto-pause) |

## Using the SDK

```cpp
teloro::Client client(cfg, clock, outbox, uplink);
client.begin();
client.publish("temperature", 23.4);   // number
client.publish("pump_on", true);       // boolean
client.publish("status", "running");   // text
client.loop();                          // call often
```

What the client guarantees:

- Every sample goes to flash before any send. A batch leaves flash only after the cloud acks it.
- During an outage it backs off (2 s doubling up to 5 min) and replays in order when the link returns.
- Readings taken before the clock is set wait in RAM and are timestamped correctly once SNTP answers.
- If the activation token is rejected (expired after 5 years, or revoked) data is kept and sends pause.

OTA: images are signed with `backend/cmd/teloro-fwsign` (ECDSA P-256). The
device checks the manifest signature before erasing anything, verifies the
SHA-256 while streaming and again by reading back the flash, boots the new
image in trial mode, and rolls back automatically if it does not reach the
cloud within 3 boots.

## Build and test (host)

```sh
cmake -S firmware -B build && cmake --build build && ctest --test-dir build
firmware/scripts/e2e.sh build
firmware/scripts/fleet-test.sh build 500 outage
firmware/scripts/fleet-test.sh build 500 ota
```

The core compiles for Cortex-M33 at about 5 KB of code (`-Os`, no exceptions or RTTI).
