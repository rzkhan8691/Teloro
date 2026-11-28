#include "teloro/ota.h"

#include <cstdio>
#include <cstring>

namespace teloro {

namespace {

int hexVal(char c) {
    if (c >= '0' && c <= '9') return c - '0';
    if (c >= 'a' && c <= 'f') return c - 'a' + 10;
    if (c >= 'A' && c <= 'F') return c - 'A' + 10;
    return -1;
}

// Finds "key":"value" and copies value (without quotes) to out.
bool jsonString(const char* j, size_t len, const char* key, char* out, size_t cap) {
    char pat[40];
    std::snprintf(pat, sizeof pat, "\"%s\"", key);
    const size_t pl = std::strlen(pat);
    for (size_t i = 0; i + pl <= len; ++i) {
        if (std::memcmp(j + i, pat, pl) != 0) continue;
        size_t p = i + pl;
        while (p < len && (j[p] == ' ' || j[p] == ':')) ++p;
        if (p >= len || j[p] != '"') return false;
        ++p;
        size_t n = 0;
        while (p < len && j[p] != '"') {
            if (n + 1 >= cap) return false;
            out[n++] = j[p++];
        }
        out[n] = '\0';
        return p < len;
    }
    return false;
}

bool jsonU32(const char* j, size_t len, const char* key, uint32_t& out) {
    char pat[40];
    std::snprintf(pat, sizeof pat, "\"%s\"", key);
    const size_t pl = std::strlen(pat);
    for (size_t i = 0; i + pl <= len; ++i) {
        if (std::memcmp(j + i, pat, pl) != 0) continue;
        size_t p = i + pl;
        while (p < len && (j[p] == ' ' || j[p] == ':')) ++p;
        uint64_t v = 0;
        size_t digits = 0;
        while (p < len && j[p] >= '0' && j[p] <= '9') {
            v = v * 10 + static_cast<uint64_t>(j[p++] - '0');
            if (v > 0xFFFFFFFFu) return false;
            ++digits;
        }
        out = static_cast<uint32_t>(v);
        return digits > 0;
    }
    return false;
}

bool unhex(const char* s, uint8_t* out, size_t cap, size_t& n) {
    const size_t len = std::strlen(s);
    if (len % 2 || len / 2 > cap) return false;
    for (size_t i = 0; i < len; i += 2) {
        int a = hexVal(s[i]), b = hexVal(s[i + 1]);
        if (a < 0 || b < 0) return false;
        out[i / 2] = static_cast<uint8_t>(a << 4 | b);
    }
    n = len / 2;
    return true;
}

}  // namespace

bool parseManifest(const char* j, size_t len, Manifest& m) {
    m = Manifest{};
    char hex[2 * sizeof m.sig + 1];
    size_t n;
    if (!jsonString(j, len, "version", m.version, sizeof m.version) || m.version[0] == '\0') return false;
    if (!jsonU32(j, len, "size", m.size) || m.size == 0) return false;
    if (!jsonString(j, len, "sha256", hex, sizeof hex) || !unhex(hex, m.sha256, sizeof m.sha256, n) || n != 32)
        return false;
    if (!jsonString(j, len, "sig", hex, sizeof hex) || !unhex(hex, m.sig, sizeof m.sig, m.sigLen) || m.sigLen < 8)
        return false;
    return true;
}

void manifestDigest(Sha256& sha, const Manifest& m, uint8_t out[32]) {
    char msg[160];
    char hex[65];
    for (int i = 0; i < 32; ++i) std::snprintf(hex + 2 * i, 3, "%02x", m.sha256[i]);
    int n = std::snprintf(msg, sizeof msg, "teloro-fw:v1:%s:%lu:%s", m.version, static_cast<unsigned long>(m.size), hex);
    sha.begin();
    sha.update(reinterpret_cast<const uint8_t*>(msg), static_cast<size_t>(n));
    sha.finish(out);
}

void OtaUpdater::onBoot() {
    if (boot_.trialPending() && boot_.trialBoots() > maxTrialBoots_) {
        boot_.rollback();
        boot_.reboot();
    }
}

void OtaUpdater::confirmHealthy() {
    if (boot_.trialPending()) boot_.confirm();
}

OtaError OtaUpdater::begin(const Manifest& m) {
    if (state_ == OtaState::Receiving) return OtaError::Busy;
    m_ = m;
    written_ = 0;
    err_ = OtaError::None;
    if (std::strcmp(m.version, running_) == 0) return fail(OtaError::SameVersion);
    if (m.size > flash_.capacity()) return fail(OtaError::TooLarge);
    // Check the signature on the manifest before touching flash, so a forged
    // manifest cannot even erase the spare slot.
    uint8_t digest[32];
    manifestDigest(sha_, m_, digest);
    if (!verifier_.verifyP256(key_, digest, m_.sig, m_.sigLen)) return fail(OtaError::BadSignature);
    if (!flash_.erase(m.size)) return fail(OtaError::Erase);
    sha_.begin();
    state_ = OtaState::Receiving;
    return OtaError::None;
}

OtaError OtaUpdater::write(const uint8_t* data, size_t len) {
    if (state_ != OtaState::Receiving) return OtaError::Busy;
    if (written_ + len > m_.size) return fail(OtaError::Overflow);
    if (!flash_.write(written_, data, len)) return fail(OtaError::Write);
    sha_.update(data, len);
    written_ += static_cast<uint32_t>(len);
    return OtaError::None;
}

OtaError OtaUpdater::finish() {
    if (state_ != OtaState::Receiving) return OtaError::Busy;
    if (written_ != m_.size) return fail(OtaError::ShortImage);
    uint8_t got[32];
    sha_.finish(got);
    if (std::memcmp(got, m_.sha256, 32) != 0) return fail(OtaError::HashMismatch);
    // Re-read flash and hash again: catches silent flash write corruption.
    sha_.begin();
    uint8_t buf[256];
    for (uint32_t off = 0; off < m_.size;) {
        const size_t n = m_.size - off < sizeof buf ? m_.size - off : sizeof buf;
        if (!flash_.read(off, buf, n)) return fail(OtaError::Write);
        sha_.update(buf, n);
        off += static_cast<uint32_t>(n);
    }
    sha_.finish(got);
    if (std::memcmp(got, m_.sha256, 32) != 0) return fail(OtaError::HashMismatch);
    if (!boot_.activateInactive()) return fail(OtaError::Activate);
    state_ = OtaState::Activated;
    return OtaError::None;
}

void OtaUpdater::abort() {
    if (state_ == OtaState::Receiving) state_ = OtaState::Idle;
}

}  // namespace teloro
