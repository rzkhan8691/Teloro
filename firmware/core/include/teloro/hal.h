// Teloro firmware SDK: hardware abstraction layer.
//
// The SDK core is plain C++17 with no heap allocation and no exceptions.
// Everything board-specific sits behind these interfaces; a board port
// implements them once (see ports/posix for the host build and
// ports/rtl8721dm for the reference board).
#pragma once

#include <cstddef>
#include <cstdint>

namespace teloro {

// Wall clock and monotonic clock.
class Clock {
public:
    virtual ~Clock() = default;
    // Milliseconds since the Unix epoch. Only meaningful when synced().
    virtual uint64_t unixMillis() = 0;
    // Monotonic milliseconds since boot (wraps after ~49 days; the SDK
    // only compares differences, so wrap is harmless).
    virtual uint32_t monoMillis() = 0;
    // True once the wall clock has been set (SNTP, RTC, cellular time).
    virtual bool synced() = 0;
};

// A byte stream to the cloud, plain TCP or TLS.
class Socket {
public:
    virtual ~Socket() = default;
    virtual bool connect(const char* host, uint16_t port, bool tls) = 0;
    // Returns bytes written or -1.
    virtual int write(const uint8_t* data, size_t len) = 0;
    // Returns bytes read, 0 on orderly close, -1 on error or timeout.
    virtual int read(uint8_t* buf, size_t cap, uint32_t timeoutMs) = 0;
    virtual void close() = 0;
};

// Incremental SHA-256.
class Sha256 {
public:
    virtual ~Sha256() = default;
    virtual void begin() = 0;
    virtual void update(const uint8_t* data, size_t len) = 0;
    virtual void finish(uint8_t out[32]) = 0;
};

// ECDSA P-256 signature verification over a 32-byte digest.
class SignatureVerifier {
public:
    virtual ~SignatureVerifier() = default;
    // publicKey is the 65-byte uncompressed point (0x04 || X || Y).
    virtual bool verifyP256(const uint8_t publicKey[65], const uint8_t digest[32],
                            const uint8_t* derSig, size_t derLen) = 0;
};

// The inactive firmware slot that OTA writes into.
class OtaFlash {
public:
    virtual ~OtaFlash() = default;
    virtual size_t capacity() = 0;
    virtual bool erase(size_t len) = 0;
    virtual bool write(size_t offset, const uint8_t* data, size_t len) = 0;
    virtual bool read(size_t offset, uint8_t* data, size_t len) = 0;
};

// Bootloader interface for A/B images with confirm-or-rollback.
class BootControl {
public:
    virtual ~BootControl() = default;
    // Make the freshly written inactive slot boot next, in trial mode.
    virtual bool activateInactive() = 0;
    // True when running a trial image that has not been confirmed yet.
    virtual bool trialPending() = 0;
    // Number of boots of the current trial image.
    virtual uint8_t trialBoots() = 0;
    // Make the trial image permanent.
    virtual bool confirm() = 0;
    // Switch back to the previous image (takes effect on reboot).
    virtual bool rollback() = 0;
    virtual void reboot() = 0;
};

}  // namespace teloro
