#include "posix_port.h"

#include <arpa/inet.h>
#include <netdb.h>
#include <openssl/core_names.h>
#include <openssl/param_build.h>
#include <poll.h>
#include <sys/socket.h>
#include <unistd.h>

#include <chrono>
#include <cstdio>
#include <cstring>
#include <fstream>
#include <vector>

namespace teloro::posix {

uint64_t PosixClock::unixMillis() {
    using namespace std::chrono;
    return static_cast<uint64_t>(duration_cast<milliseconds>(system_clock::now().time_since_epoch()).count());
}

uint32_t PosixClock::monoMillis() {
    using namespace std::chrono;
    return static_cast<uint32_t>(duration_cast<milliseconds>(steady_clock::now().time_since_epoch()).count());
}

bool PosixSocket::connect(const char* host, uint16_t port, bool tls) {
    close();
    if (tls) return false;  // host port is plain TCP only
    addrinfo hints{}, *res = nullptr;
    hints.ai_family = AF_UNSPEC;
    hints.ai_socktype = SOCK_STREAM;
    char p[8];
    std::snprintf(p, sizeof p, "%u", port);
    if (getaddrinfo(host, p, &hints, &res) != 0) return false;
    for (addrinfo* a = res; a; a = a->ai_next) {
        fd_ = ::socket(a->ai_family, a->ai_socktype, a->ai_protocol);
        if (fd_ < 0) continue;
        if (::connect(fd_, a->ai_addr, a->ai_addrlen) == 0) break;
        ::close(fd_);
        fd_ = -1;
    }
    freeaddrinfo(res);
    return fd_ >= 0;
}

int PosixSocket::write(const uint8_t* d, size_t n) {
    if (fd_ < 0) return -1;
    ssize_t w = ::send(fd_, d, n, MSG_NOSIGNAL);
    return w < 0 ? -1 : static_cast<int>(w);
}

int PosixSocket::read(uint8_t* buf, size_t cap, uint32_t timeoutMs) {
    if (fd_ < 0) return -1;
    pollfd pf{fd_, POLLIN, 0};
    if (poll(&pf, 1, static_cast<int>(timeoutMs)) <= 0) return -1;
    ssize_t r = ::recv(fd_, buf, cap, 0);
    return r < 0 ? -1 : static_cast<int>(r);
}

void PosixSocket::close() {
    if (fd_ >= 0) ::close(fd_);
    fd_ = -1;
}

FileSlotStorage::FileSlotStorage(std::string path, size_t slots, size_t size)
    : path_(std::move(path)), slots_(slots), size_(size) {
    std::fstream f(path_ + ".slots", std::ios::in | std::ios::binary);
    if (!f) {
        std::ofstream o(path_ + ".slots", std::ios::binary);
        std::vector<char> zero(slots_ * size_, 0);
        o.write(zero.data(), static_cast<std::streamsize>(zero.size()));
    }
}

bool FileSlotStorage::write(size_t slot, const uint8_t* d, size_t n) {
    std::fstream f(path_ + ".slots", std::ios::in | std::ios::out | std::ios::binary);
    if (!f || slot >= slots_ || n > size_) return false;
    f.seekp(static_cast<std::streamoff>(slot * size_));
    f.write(reinterpret_cast<const char*>(d), static_cast<std::streamsize>(n));
    f.flush();
    return static_cast<bool>(f);
}

bool FileSlotStorage::read(size_t slot, uint8_t* d, size_t n) {
    std::ifstream f(path_ + ".slots", std::ios::binary);
    if (!f || slot >= slots_ || n > size_) return false;
    f.seekg(static_cast<std::streamoff>(slot * size_));
    f.read(reinterpret_cast<char*>(d), static_cast<std::streamsize>(n));
    return static_cast<bool>(f);
}

bool FileSlotStorage::saveHeader(const uint8_t* d, size_t n) {
    const std::string tmp = path_ + ".hdr.tmp";
    {
        std::ofstream o(tmp, std::ios::binary | std::ios::trunc);
        o.write(reinterpret_cast<const char*>(d), static_cast<std::streamsize>(n));
        if (!o) return false;
    }
    return std::rename(tmp.c_str(), (path_ + ".hdr").c_str()) == 0;
}

bool FileSlotStorage::loadHeader(uint8_t* d, size_t n) {
    std::ifstream f(path_ + ".hdr", std::ios::binary);
    if (!f) return false;
    f.read(reinterpret_cast<char*>(d), static_cast<std::streamsize>(n));
    return static_cast<size_t>(f.gcount()) == n;
}

OpenSslSha256::OpenSslSha256() : ctx_(EVP_MD_CTX_new()) {}
OpenSslSha256::~OpenSslSha256() { EVP_MD_CTX_free(ctx_); }
void OpenSslSha256::begin() { EVP_DigestInit_ex(ctx_, EVP_sha256(), nullptr); }
void OpenSslSha256::update(const uint8_t* d, size_t n) { EVP_DigestUpdate(ctx_, d, n); }
void OpenSslSha256::finish(uint8_t out[32]) {
    unsigned int n = 32;
    EVP_DigestFinal_ex(ctx_, out, &n);
}

bool OpenSslVerifier::verifyP256(const uint8_t pub[65], const uint8_t digest[32], const uint8_t* sig, size_t sigLen) {
    OSSL_PARAM_BLD* bld = OSSL_PARAM_BLD_new();
    OSSL_PARAM_BLD_push_utf8_string(bld, OSSL_PKEY_PARAM_GROUP_NAME, "prime256v1", 0);
    OSSL_PARAM_BLD_push_octet_string(bld, OSSL_PKEY_PARAM_PUB_KEY, pub, 65);
    OSSL_PARAM* params = OSSL_PARAM_BLD_to_param(bld);
    EVP_PKEY_CTX* kctx = EVP_PKEY_CTX_new_from_name(nullptr, "EC", nullptr);
    EVP_PKEY* key = nullptr;
    bool ok = kctx && EVP_PKEY_fromdata_init(kctx) > 0 &&
              EVP_PKEY_fromdata(kctx, &key, EVP_PKEY_PUBLIC_KEY, params) > 0;
    if (ok) {
        EVP_PKEY_CTX* vctx = EVP_PKEY_CTX_new(key, nullptr);
        ok = vctx && EVP_PKEY_verify_init(vctx) > 0 && EVP_PKEY_verify(vctx, sig, sigLen, digest, 32) == 1;
        EVP_PKEY_CTX_free(vctx);
    }
    EVP_PKEY_free(key);
    EVP_PKEY_CTX_free(kctx);
    OSSL_PARAM_free(params);
    OSSL_PARAM_BLD_free(bld);
    return ok;
}

bool FileOtaFlash::erase(size_t len) {
    if (len > cap_) return false;
    std::ofstream o(path_, std::ios::binary | std::ios::trunc);
    std::vector<char> ff(len, static_cast<char>(0xFF));
    o.write(ff.data(), static_cast<std::streamsize>(ff.size()));
    return static_cast<bool>(o);
}

bool FileOtaFlash::write(size_t off, const uint8_t* d, size_t n) {
    std::fstream f(path_, std::ios::in | std::ios::out | std::ios::binary);
    if (!f || off + n > cap_) return false;
    f.seekp(static_cast<std::streamoff>(off));
    f.write(reinterpret_cast<const char*>(d), static_cast<std::streamsize>(n));
    return static_cast<bool>(f);
}

bool FileOtaFlash::read(size_t off, uint8_t* d, size_t n) {
    std::ifstream f(path_, std::ios::binary);
    if (!f) return false;
    f.seekg(static_cast<std::streamoff>(off));
    f.read(reinterpret_cast<char*>(d), static_cast<std::streamsize>(n));
    return static_cast<size_t>(f.gcount()) == n;
}

FileBootControl::FileBootControl(std::string path) : path_(std::move(path)) {
    std::ifstream f(path_);
    int a = 0, t = 0, b = 0;
    if (f >> a >> t >> b) {
        active_ = a;
        trial_ = t != 0;
        boots_ = static_cast<uint8_t>(b);
    }
}

bool FileBootControl::save() {
    std::ofstream o(path_, std::ios::trunc);
    o << active_ << ' ' << (trial_ ? 1 : 0) << ' ' << static_cast<int>(boots_) << '\n';
    return static_cast<bool>(o);
}

bool FileBootControl::activateInactive() {
    active_ = 1 - active_;
    trial_ = true;
    boots_ = 0;
    return save();
}

bool FileBootControl::confirm() {
    trial_ = false;
    boots_ = 0;
    return save();
}

bool FileBootControl::rollback() {
    active_ = 1 - active_;
    trial_ = false;
    boots_ = 0;
    return save();
}

void FileBootControl::simulateBoot() {
    rebootRequested = false;
    if (trial_) ++boots_;
    save();
}

}  // namespace teloro::posix
