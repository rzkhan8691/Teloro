// Board configuration for the RTL8721DM reference board (Realtek Ameba-D,
// KM4 Cortex-M33 application core, 2.4/5 GHz Wi-Fi, BLE 5).
//
// Flash layout values below MUST match the partition table of the SDK
// version in use (component/soc/realtek/amebad/fwlib/usrcfg). They are
// checked during hardware bring-up; see README.md.
#pragma once

// 4 KB erase sectors on the on-board SPI NOR flash.
#define TELORO_FLASH_SECTOR 0x1000

// Store-and-forward outbox: 256 slots x 512 B = 128 KB + one header sector.
// With 8 samples per batch and one batch every 10 s that is ~43 minutes of
// offline buffering; raise TELORO_OUTBOX_SLOTS if more is needed.
#define TELORO_OUTBOX_BASE    0x003D0000
#define TELORO_OUTBOX_SLOTS   256
#define TELORO_OUTBOX_SLOT_SZ 512
#define TELORO_OUTBOX_HDR     (TELORO_OUTBOX_BASE + TELORO_OUTBOX_SLOTS * TELORO_OUTBOX_SLOT_SZ)

// Boot record (active slot, trial flag, trial boot count), two sectors used
// alternately so a power cut while writing never loses the record.
#define TELORO_BOOTREC_A 0x003F0000
#define TELORO_BOOTREC_B 0x003F1000

// Factory provisioning record: device ID, activation token, server host.
#define TELORO_PROVISION_ADDR 0x003F2000

// Application image slots (KM4 OTA1 / OTA2 regions).
#define TELORO_IMAGE_A_ADDR 0x00106000
#define TELORO_IMAGE_B_ADDR 0x00206000
#define TELORO_IMAGE_MAX    0x000F0000
