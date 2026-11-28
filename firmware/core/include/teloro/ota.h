// Teloro firmware SDK: over-the-air updates.
//
// Flow:
//   1. The cloud sends a manifest: version, image size, SHA-256 of the image
//      and an ECDSA P-256 signature made with Teloro's firmware signing key.
//   2. begin(manifest) erases the inactive slot; write() streams the image in.
//   3. finish() checks the size, the hash and the signature, then asks the
//      bootloader to boot the new image once, in trial mode.
//   4. After reboot, the new image must reach the cloud (first ack) within
//      maxTrialBoots boots, otherwise onBoot() rolls back to the old image.
//
// Signed message: SHA-256 of "teloro-fw:v1:<version>:<size>:<sha256 hex>"
// (see backend/cmd/teloro-fwsign), so a signature cannot be replayed onto a
// different image, size or version.
#pragma once

#include <cstddef>
#include <cstdint>

#include "teloro/hal.h"

namespace teloro {

struct Manifest {
    char version[32];
    uint32_t size;
    uint8_t sha256[32];
    uint8_t sig[80];  // DER-encoded ECDSA signature (<= 72 bytes for P-256)
    size_t sigLen;
};

enum class OtaState : uint8_t { Idle, Receiving, Activated, Failed };

enum class OtaError : uint8_t {
    None, Busy, TooLarge, Erase, Write, Overflow, ShortImage, HashMismatch, BadSignature, Activate, SameVersion,
};

// Parses the manifest JSON the cloud sends:
// {"version":"2.4.0","size":123456,"sha256":"<64 hex>","sig":"<DER hex>"}
bool parseManifest(const char* json, size_t len, Manifest& out);

// Computes the digest that the signature covers.
void manifestDigest(Sha256& sha, const Manifest& m, uint8_t out[32]);

class OtaUpdater {
public:
    OtaUpdater(OtaFlash& flash, BootControl& boot, Sha256& sha, SignatureVerifier& verifier,
               const uint8_t signingKey[65], const char* runningVersion, uint8_t maxTrialBoots = 3)
        : flash_(flash), boot_(boot), sha_(sha), verifier_(verifier), key_(signingKey),
          running_(runningVersion), maxTrialBoots_(maxTrialBoots) {}

    // Call early in setup(). Rolls back and reboots if a trial image has
    // failed to come up healthy too many times.
    void onBoot();
    // Call when the device is healthy (e.g. Client::onFirstAck).
    void confirmHealthy();

    OtaError begin(const Manifest& m);
    OtaError write(const uint8_t* data, size_t len);
    OtaError finish();  // on success the caller reboots when convenient
    void abort();

    OtaState state() const { return state_; }
    const char* runningVersion() const { return running_; }
    bool trialPending() { return boot_.trialPending(); }
    OtaError lastError() const { return err_; }
    uint32_t received() const { return written_; }
    uint8_t percent() const { return m_.size ? static_cast<uint8_t>(written_ * 100ULL / m_.size) : 0; }

private:
    OtaError fail(OtaError e) {
        state_ = OtaState::Failed;
        err_ = e;
        return e;
    }

    OtaFlash& flash_;
    BootControl& boot_;
    Sha256& sha_;
    SignatureVerifier& verifier_;
    const uint8_t* key_;
    const char* running_;
    uint8_t maxTrialBoots_;
    Manifest m_{};
    uint32_t written_ = 0;
    OtaState state_ = OtaState::Idle;
    OtaError err_ = OtaError::None;
};

}  // namespace teloro
