// RTL8721DM (Ameba-D) port of the Teloro HAL, built inside the Realtek
// Ameba-D SDK (FreeRTOS + lwIP + mbedTLS).
#pragma once

#include "teloro/hal.h"
#include "teloro/outbox.h"

namespace teloro::rtl {

class RtlClock : public Clock {
public:
    uint64_t unixMillis() override;
    uint32_t monoMillis() override;
    bool synced() override;
};

// lwIP socket with optional mbedTLS. The CA bundle pins the Teloro
// ingestion endpoint's issuing CA.
class RtlSocket : public Socket {
public:
    explicit RtlSocket(const char* caPem) : caPem_(caPem) {}
    ~RtlSocket() override { close(); }
    bool connect(const char* host, uint16_t port, bool tls) override;
    int write(const uint8_t* data, size_t len) override;
    int read(uint8_t* buf, size_t cap, uint32_t timeoutMs) override;
    void close() override;

private:
    const char* caPem_;
    int fd_ = -1;
    bool tls_ = false;
    struct Tls;
    Tls* t_ = nullptr;
};

// Outbox in raw flash sectors. Slots are rewritten sector by sector
// (8 slots of 512 B per 4 KB sector) using a RAM copy of the sector.
class FlashSlotStorage : public SlotStorage {
public:
    size_t slotCount() const override;
    size_t slotSize() const override;
    bool write(size_t slot, const uint8_t* data, size_t len) override;
    bool read(size_t slot, uint8_t* data, size_t len) override;
    bool saveHeader(const uint8_t* data, size_t len) override;
    bool loadHeader(uint8_t* data, size_t len) override;
};

class MbedSha256 : public Sha256 {
public:
    MbedSha256();
    ~MbedSha256() override;
    void begin() override;
    void update(const uint8_t* data, size_t len) override;
    void finish(uint8_t out[32]) override;

private:
    alignas(8) unsigned char ctx_[128];  // mbedtls_sha256_context
};

class MbedVerifier : public SignatureVerifier {
public:
    bool verifyP256(const uint8_t publicKey[65], const uint8_t digest[32], const uint8_t* derSig,
                    size_t derLen) override;
};

class FlashOta : public OtaFlash {
public:
    size_t capacity() override;
    bool erase(size_t len) override;
    bool write(size_t offset, const uint8_t* data, size_t len) override;
    bool read(size_t offset, uint8_t* data, size_t len) override;
};

class RtlBootControl : public BootControl {
public:
    RtlBootControl();
    bool activateInactive() override;
    bool trialPending() override;
    uint8_t trialBoots() override;
    bool confirm() override;
    bool rollback() override;
    void reboot() override;
    // Call once at startup: counts a trial boot.
    void countBoot();
};

// Factory provisioning record.
struct Provisioning {
    char deviceId[40];
    char host[64];
    unsigned short port;
    char token[480];
};
bool loadProvisioning(Provisioning& out);

}  // namespace teloro::rtl
