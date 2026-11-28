// Host (Linux/macOS) port of the Teloro HAL. Used for unit tests, the
// device simulator and CI end-to-end tests. Plain TCP only; TLS on the host
// is not needed because tests run against a local server.
#pragma once

#include <openssl/evp.h>

#include <string>

#include "teloro/hal.h"
#include "teloro/outbox.h"

namespace teloro::posix {

class PosixClock : public Clock {
public:
    uint64_t unixMillis() override;
    uint32_t monoMillis() override;
    bool synced() override { return synced_; }
    void setSynced(bool s) { synced_ = s; }

private:
    bool synced_ = true;
};

class PosixSocket : public Socket {
public:
    ~PosixSocket() override { close(); }
    bool connect(const char* host, uint16_t port, bool tls) override;
    int write(const uint8_t* data, size_t len) override;
    int read(uint8_t* buf, size_t cap, uint32_t timeoutMs) override;
    void close() override;

private:
    int fd_ = -1;
};

// Outbox slots in a single file; header in a sidecar file written atomically
// (write temp + rename), mirroring how the flash port commits its header.
class FileSlotStorage : public SlotStorage {
public:
    FileSlotStorage(std::string path, size_t slots, size_t slotSize);
    size_t slotCount() const override { return slots_; }
    size_t slotSize() const override { return size_; }
    bool write(size_t slot, const uint8_t* data, size_t len) override;
    bool read(size_t slot, uint8_t* data, size_t len) override;
    bool saveHeader(const uint8_t* data, size_t len) override;
    bool loadHeader(uint8_t* data, size_t len) override;

private:
    std::string path_;
    size_t slots_, size_;
};

class OpenSslSha256 : public Sha256 {
public:
    OpenSslSha256();
    ~OpenSslSha256() override;
    void begin() override;
    void update(const uint8_t* data, size_t len) override;
    void finish(uint8_t out[32]) override;

private:
    EVP_MD_CTX* ctx_;
};

class OpenSslVerifier : public SignatureVerifier {
public:
    bool verifyP256(const uint8_t publicKey[65], const uint8_t digest[32], const uint8_t* derSig,
                    size_t derLen) override;
};

// Spare slot as a file.
class FileOtaFlash : public OtaFlash {
public:
    FileOtaFlash(std::string path, size_t capacity) : path_(std::move(path)), cap_(capacity) {}
    size_t capacity() override { return cap_; }
    bool erase(size_t len) override;
    bool write(size_t offset, const uint8_t* data, size_t len) override;
    bool read(size_t offset, uint8_t* data, size_t len) override;

private:
    std::string path_;
    size_t cap_;
};

// Simulated A/B bootloader state kept in a small file.
class FileBootControl : public BootControl {
public:
    explicit FileBootControl(std::string path);
    bool activateInactive() override;
    bool trialPending() override { return trial_; }
    uint8_t trialBoots() override { return boots_; }
    bool confirm() override;
    bool rollback() override;
    void reboot() override { rebootRequested = true; }
    // Simulates the bootloader side of a reboot.
    void simulateBoot();
    int activeSlot() const { return active_; }
    bool rebootRequested = false;

private:
    bool save();
    std::string path_;
    int active_ = 0;
    bool trial_ = false;
    uint8_t boots_ = 0;
};

}  // namespace teloro::posix
