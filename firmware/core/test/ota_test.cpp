// OTA tests using the host port (OpenSSL for SHA-256 and ECDSA).
#include <openssl/core_names.h>
#include <openssl/ec.h>
#include <openssl/evp.h>

#include <cstdio>
#include <cstring>
#include <string>
#include <vector>

#include "../../ports/posix/posix_port.h"
#include "check.h"
#include "teloro/ota.h"

using namespace teloro;
using namespace teloro::posix;

struct Signer {
    EVP_PKEY* key = EVP_EC_gen("P-256");
    uint8_t pub[65];
    Signer() {
        size_t n = 0;
        EVP_PKEY_get_octet_string_param(key, OSSL_PKEY_PARAM_PUB_KEY, pub, sizeof pub, &n);
    }
    ~Signer() { EVP_PKEY_free(key); }
    size_t sign(const uint8_t digest[32], uint8_t* out, size_t cap) {
        EVP_PKEY_CTX* c = EVP_PKEY_CTX_new(key, nullptr);
        EVP_PKEY_sign_init(c);
        size_t n = cap;
        EVP_PKEY_sign(c, out, &n, digest, 32);
        EVP_PKEY_CTX_free(c);
        return n;
    }
};

static Manifest makeManifest(Signer& s, const std::vector<uint8_t>& img, const char* version) {
    Manifest m{};
    std::snprintf(m.version, sizeof m.version, "%s", version);
    m.size = static_cast<uint32_t>(img.size());
    OpenSslSha256 sha;
    sha.begin();
    sha.update(img.data(), img.size());
    sha.finish(m.sha256);
    uint8_t d[32];
    manifestDigest(sha, m, d);
    m.sigLen = s.sign(d, m.sig, sizeof m.sig);
    return m;
}

static std::string toHex(const uint8_t* b, size_t n) {
    std::string s;
    char t[3];
    for (size_t i = 0; i < n; ++i) {
        std::snprintf(t, sizeof t, "%02x", b[i]);
        s += t;
    }
    return s;
}

int main() {
    const std::string dir = std::string(std::getenv("TMPDIR") ? std::getenv("TMPDIR") : "/tmp") + "/teloro-ota-test-";
    std::remove((dir + "boot").c_str());
    Signer signer, attacker;
    std::vector<uint8_t> img(70000);
    for (size_t i = 0; i < img.size(); ++i) img[i] = static_cast<uint8_t>(i * 31 + 7);

    FileOtaFlash flash(dir + "slot", 256 * 1024);
    FileBootControl boot(dir + "boot");
    OpenSslSha256 sha;
    OpenSslVerifier ver;
    OtaUpdater ota(flash, boot, sha, ver, signer.pub, "2.3.1");

    // Manifest JSON round-trip.
    Manifest m = makeManifest(signer, img, "2.4.0");
    std::string json = "{\"version\":\"2.4.0\",\"size\":" + std::to_string(m.size) + ",\"sha256\":\"" +
                       toHex(m.sha256, 32) + "\",\"sig\":\"" + toHex(m.sig, m.sigLen) + "\"}";
    Manifest parsed;
    CHECK(parseManifest(json.c_str(), json.size(), parsed));
    CHECK(parsed.size == m.size && parsed.sigLen == m.sigLen && std::memcmp(parsed.sha256, m.sha256, 32) == 0);

    // Happy path: stream in chunks, verify, activate trial.
    CHECK(ota.begin(parsed) == OtaError::None);
    for (size_t off = 0; off < img.size(); off += 1000)
        CHECK(ota.write(img.data() + off, std::min<size_t>(1000, img.size() - off)) == OtaError::None);
    CHECK(ota.percent() == 100);
    CHECK(ota.finish() == OtaError::None);
    CHECK(ota.state() == OtaState::Activated);
    CHECK(boot.trialPending() && boot.activeSlot() == 1);

    // New image boots and reaches the cloud: confirmed.
    boot.simulateBoot();
    OtaUpdater after(flash, boot, sha, ver, signer.pub, "2.4.0");
    after.onBoot();
    CHECK(!boot.rebootRequested);
    after.confirmHealthy();
    CHECK(!boot.trialPending() && boot.activeSlot() == 1);

    // Bad image that never comes up healthy: rolled back after 3 trial boots.
    Manifest m2 = makeManifest(signer, img, "2.5.0");
    OtaUpdater ota2(flash, boot, sha, ver, signer.pub, "2.4.0");
    CHECK(ota2.begin(m2) == OtaError::None);
    ota2.write(img.data(), img.size());
    CHECK(ota2.finish() == OtaError::None && boot.activeSlot() == 0);
    for (int i = 0; i < 4 && !boot.rebootRequested; ++i) {
        boot.simulateBoot();
        OtaUpdater(flash, boot, sha, ver, signer.pub, "2.5.0").onBoot();
    }
    CHECK(boot.rebootRequested && !boot.trialPending() && boot.activeSlot() == 1);

    // Signed by someone else: refused before flash is touched.
    Manifest forged = makeManifest(attacker, img, "9.9.9");
    OtaUpdater ota3(flash, boot, sha, ver, signer.pub, "2.4.0");
    CHECK(ota3.begin(forged) == OtaError::BadSignature);

    // Correct manifest but tampered image bytes: hash mismatch, no activation.
    Manifest m4 = makeManifest(signer, img, "2.6.0");
    std::vector<uint8_t> bad = img;
    bad[1234] ^= 0x01;
    OtaUpdater ota4(flash, boot, sha, ver, signer.pub, "2.4.0");
    CHECK(ota4.begin(m4) == OtaError::None);
    ota4.write(bad.data(), bad.size());
    int slotBefore = boot.activeSlot();
    CHECK(ota4.finish() == OtaError::HashMismatch && boot.activeSlot() == slotBefore);

    // Version tampering invalidates the signature.
    Manifest m5 = makeManifest(signer, img, "2.7.0");
    std::snprintf(m5.version, sizeof m5.version, "3.0.0");
    CHECK(OtaUpdater(flash, boot, sha, ver, signer.pub, "2.4.0").begin(m5) == OtaError::BadSignature);

    // Too large, same version, short image.
    Manifest big = makeManifest(signer, std::vector<uint8_t>(300 * 1024), "2.8.0");
    CHECK(OtaUpdater(flash, boot, sha, ver, signer.pub, "2.4.0").begin(big) == OtaError::TooLarge);
    CHECK(OtaUpdater(flash, boot, sha, ver, signer.pub, "2.4.0").begin(makeManifest(signer, img, "2.4.0")) ==
          OtaError::SameVersion);
    OtaUpdater ota6(flash, boot, sha, ver, signer.pub, "2.4.0");
    ota6.begin(makeManifest(signer, img, "2.9.0"));
    ota6.write(img.data(), 100);
    CHECK(ota6.finish() == OtaError::ShortImage);
    TEST_MAIN_END("ota");
}
