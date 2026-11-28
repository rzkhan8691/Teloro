# RTL8721DM reference board port

Port of the Teloro firmware SDK to the Realtek RTL8721DM (Ameba-D) Wi-Fi/BLE
module, built inside the Realtek Ameba-D SDK (FreeRTOS, lwIP, mbedTLS).

| File | Purpose |
|---|---|
| `teloro_board.h` | Flash layout: outbox, boot record, provisioning, image slots |
| `rtl_port.h/.cpp` | HAL: clock (SNTP), lwIP + mbedTLS socket, flash outbox, SHA-256, ECDSA P-256, OTA flash, A/B boot record |
| `boot_select.c` | Bootloader image selection (bring-up item, fails safe until wired) |
| `app_main.cpp` | Runtime task: provisioning, OTA trial check, Wi-Fi, sampling loop, client |
| `sensors.example.cpp` | Per-product sensor hook example (ADC flow input) |

## Building

1. Get the Ameba-D SDK from Realtek and set up its GCC toolchain.
2. Add to the KM4 application Makefile: the sources in `../../core/src`,
   `rtl_port.cpp`, `boot_select.c`, `app_main.cpp` and your `sensors.cpp`, plus
   include paths `../../core/include` and this directory.
3. Enable in the SDK config: lwIP DNS, SNTP, mbedTLS with ECDSA, ECP
   SECP256R1, SHA-256, X.509 and TLS 1.2 client; C++ support; float printf.
4. Provide `kTeloroSigningKey` (from `teloro-fwsign keygen`) and `kTeloroCaPem`.
5. Call `teloro_start()` from `main()` after the Wi-Fi driver is up.

## Status

The SDK core and its logic are tested on the host (unit tests and an end-to-end
outage test against `teloro-ingest`). This port is written against the
Ameba-D SDK APIs but has **not been compiled against the SDK or run on
hardware yet**. Items marked `BRING-UP` in the code are verified on the bench:

- [ ] Compile in the Ameba-D SDK; confirm flash addresses in `teloro_board.h` against the partition table
- [ ] `sntp_get_lasttime` and `wifi_connect` signatures for the SDK release
- [ ] `boot_select.c`: wire OTA1/OTA2 selection to the SDK's OTA helpers
- [ ] Power-loss tests: during outbox writes and during OTA
- [ ] TLS handshake to the production endpoint; RAM/stack sizing
- [ ] Factory provisioning tool writing the record at `TELORO_PROVISION_ADDR`
