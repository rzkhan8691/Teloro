// RTL8721DM (Ameba-D) HAL implementation.
//
// Build: add this directory, ../../core/src and ../../core/include to the
// KM4 application project of the Ameba-D SDK (see README.md). Requires the
// SDK's lwIP (sockets, DNS), mbedTLS (SSL, SHA-256, ECDSA) and SNTP.
//
// Items marked BRING-UP depend on the exact SDK release and are verified on
// hardware before the first production build.

#include "rtl_port.h"

#include <cstring>

extern "C" {
#include "FreeRTOS.h"
#include "task.h"
#include "device_lock.h"
#include "flash_api.h"
#include "lwip/netdb.h"
#include "lwip/sockets.h"
#include "mbedtls/ctr_drbg.h"
#include "mbedtls/ecdsa.h"
#include "mbedtls/entropy.h"
#include "mbedtls/net_sockets.h"
#include "mbedtls/sha256.h"
#include "mbedtls/ssl.h"
#include "mbedtls/x509_crt.h"
#include "sntp/sntp.h"
#include "sys_api.h"
// Provided by boot_select.c (BRING-UP): tells the Ameba-D bootloader which
// application image (0 = OTA1, 1 = OTA2) to boot next.
int teloro_bootloader_select(int slot);
int teloro_bootloader_current(void);
}

#include "teloro_board.h"

static_assert(sizeof(mbedtls_sha256_context) <= 128, "grow MbedSha256::ctx_");

namespace teloro::rtl {

namespace {

flash_t gFlash;

bool flashRead(uint32_t addr, uint8_t* d, size_t n) {
    device_mutex_lock(RT_DEV_LOCK_FLASH);
    int ok = flash_stream_read(&gFlash, addr, n, d);
    device_mutex_unlock(RT_DEV_LOCK_FLASH);
    return ok == 1;
}

bool flashErase(uint32_t addr) {
    device_mutex_lock(RT_DEV_LOCK_FLASH);
    flash_erase_sector(&gFlash, addr);
    device_mutex_unlock(RT_DEV_LOCK_FLASH);
    return true;
}

bool flashWrite(uint32_t addr, const uint8_t* d, size_t n) {
    device_mutex_lock(RT_DEV_LOCK_FLASH);
    int ok = flash_stream_write(&gFlash, addr, n, const_cast<uint8_t*>(d));
    device_mutex_unlock(RT_DEV_LOCK_FLASH);
    return ok == 1;
}

// Read-modify-write within one 4 KB sector.
bool flashUpdate(uint32_t addr, const uint8_t* d, size_t n) {
    static uint8_t sector[TELORO_FLASH_SECTOR];
    const uint32_t base = addr & ~(TELORO_FLASH_SECTOR - 1);
    const uint32_t off = addr - base;
    if (off + n > TELORO_FLASH_SECTOR) return false;
    if (!flashRead(base, sector, sizeof sector)) return false;
    std::memcpy(sector + off, d, n);
    return flashErase(base) && flashWrite(base, sector, sizeof sector);
}

}  // namespace

// ---------------- clock ----------------

uint64_t RtlClock::unixMillis() {
    long sec = 0, usec = 0;
    unsigned int tick = 0;
    sntp_get_lasttime(&sec, &usec, &tick);  // BRING-UP: signature varies by SDK release
    const uint32_t elapsed = xTaskGetTickCount() - tick;
    return static_cast<uint64_t>(sec) * 1000ULL + static_cast<uint64_t>(usec) / 1000ULL +
           elapsed * portTICK_PERIOD_MS;
}

uint32_t RtlClock::monoMillis() { return xTaskGetTickCount() * portTICK_PERIOD_MS; }

bool RtlClock::synced() {
    long sec = 0, usec = 0;
    unsigned int tick = 0;
    sntp_get_lasttime(&sec, &usec, &tick);
    return sec > 1700000000L;  // any time after Nov 2023 means SNTP has answered
}

// ---------------- socket (lwIP + mbedTLS) ----------------

struct RtlSocket::Tls {
    mbedtls_ssl_context ssl;
    mbedtls_ssl_config conf;
    mbedtls_x509_crt ca;
    mbedtls_ctr_drbg_context drbg;
    mbedtls_entropy_context entropy;
};

static int tlsSend(void* ctx, const unsigned char* b, size_t n) {
    int r = lwip_send(*static_cast<int*>(ctx), b, n, 0);
    return r < 0 ? MBEDTLS_ERR_NET_SEND_FAILED : r;
}

static int tlsRecv(void* ctx, unsigned char* b, size_t n) {
    int r = lwip_recv(*static_cast<int*>(ctx), b, n, 0);
    if (r == 0) return MBEDTLS_ERR_SSL_PEER_CLOSE_NOTIFY;
    return r < 0 ? MBEDTLS_ERR_SSL_TIMEOUT : r;
}

bool RtlSocket::connect(const char* host, uint16_t port, bool tls) {
    close();
    struct addrinfo hints {};
    struct addrinfo* res = nullptr;
    hints.ai_family = AF_INET;
    hints.ai_socktype = SOCK_STREAM;
    char p[8];
    snprintf(p, sizeof p, "%u", port);
    if (lwip_getaddrinfo(host, p, &hints, &res) != 0 || !res) return false;
    fd_ = lwip_socket(res->ai_family, res->ai_socktype, res->ai_protocol);
    bool ok = fd_ >= 0 && lwip_connect(fd_, res->ai_addr, res->ai_addrlen) == 0;
    lwip_freeaddrinfo(res);
    if (!ok) {
        close();
        return false;
    }
    tls_ = tls;
    if (!tls) return true;

    t_ = new Tls;  // one connection at a time; freed in close()
    mbedtls_ssl_init(&t_->ssl);
    mbedtls_ssl_config_init(&t_->conf);
    mbedtls_x509_crt_init(&t_->ca);
    mbedtls_ctr_drbg_init(&t_->drbg);
    mbedtls_entropy_init(&t_->entropy);
    const char* pers = "teloro";
    ok = mbedtls_ctr_drbg_seed(&t_->drbg, mbedtls_entropy_func, &t_->entropy,
                               reinterpret_cast<const unsigned char*>(pers), strlen(pers)) == 0 &&
         mbedtls_x509_crt_parse(&t_->ca, reinterpret_cast<const unsigned char*>(caPem_), strlen(caPem_) + 1) == 0 &&
         mbedtls_ssl_config_defaults(&t_->conf, MBEDTLS_SSL_IS_CLIENT, MBEDTLS_SSL_TRANSPORT_STREAM,
                                     MBEDTLS_SSL_PRESET_DEFAULT) == 0;
    if (ok) {
        mbedtls_ssl_conf_authmode(&t_->conf, MBEDTLS_SSL_VERIFY_REQUIRED);
        mbedtls_ssl_conf_ca_chain(&t_->conf, &t_->ca, nullptr);
        mbedtls_ssl_conf_rng(&t_->conf, mbedtls_ctr_drbg_random, &t_->drbg);
        ok = mbedtls_ssl_setup(&t_->ssl, &t_->conf) == 0 && mbedtls_ssl_set_hostname(&t_->ssl, host) == 0;
    }
    if (ok) {
        mbedtls_ssl_set_bio(&t_->ssl, &fd_, tlsSend, tlsRecv, nullptr);
        int r;
        while ((r = mbedtls_ssl_handshake(&t_->ssl)) != 0) {
            if (r != MBEDTLS_ERR_SSL_WANT_READ && r != MBEDTLS_ERR_SSL_WANT_WRITE) {
                ok = false;
                break;
            }
        }
    }
    if (!ok) close();
    return ok;
}

int RtlSocket::write(const uint8_t* d, size_t n) {
    if (fd_ < 0) return -1;
    if (!tls_) return lwip_send(fd_, d, n, 0);
    int r = mbedtls_ssl_write(&t_->ssl, d, n);
    return r < 0 ? -1 : r;
}

int RtlSocket::read(uint8_t* b, size_t cap, uint32_t timeoutMs) {
    if (fd_ < 0) return -1;
    struct timeval tv {
        static_cast<long>(timeoutMs / 1000), static_cast<long>((timeoutMs % 1000) * 1000)
    };
    lwip_setsockopt(fd_, SOL_SOCKET, SO_RCVTIMEO, &tv, sizeof tv);
    if (!tls_) return lwip_recv(fd_, b, cap, 0);
    int r = mbedtls_ssl_read(&t_->ssl, b, cap);
    if (r == MBEDTLS_ERR_SSL_PEER_CLOSE_NOTIFY) return 0;
    return r < 0 ? -1 : r;
}

void RtlSocket::close() {
    if (t_) {
        mbedtls_ssl_close_notify(&t_->ssl);
        mbedtls_ssl_free(&t_->ssl);
        mbedtls_ssl_config_free(&t_->conf);
        mbedtls_x509_crt_free(&t_->ca);
        mbedtls_ctr_drbg_free(&t_->drbg);
        mbedtls_entropy_free(&t_->entropy);
        delete t_;
        t_ = nullptr;
    }
    if (fd_ >= 0) lwip_close(fd_);
    fd_ = -1;
}

// ---------------- outbox storage ----------------

size_t FlashSlotStorage::slotCount() const { return TELORO_OUTBOX_SLOTS; }
size_t FlashSlotStorage::slotSize() const { return TELORO_OUTBOX_SLOT_SZ; }

bool FlashSlotStorage::write(size_t slot, const uint8_t* d, size_t n) {
    if (slot >= TELORO_OUTBOX_SLOTS || n > TELORO_OUTBOX_SLOT_SZ) return false;
    return flashUpdate(TELORO_OUTBOX_BASE + slot * TELORO_OUTBOX_SLOT_SZ, d, n);
}

bool FlashSlotStorage::read(size_t slot, uint8_t* d, size_t n) {
    if (slot >= TELORO_OUTBOX_SLOTS || n > TELORO_OUTBOX_SLOT_SZ) return false;
    return flashRead(TELORO_OUTBOX_BASE + slot * TELORO_OUTBOX_SLOT_SZ, d, n);
}

// Header: [u32 crc][u32 len][payload], alternating between two halves of the
// header sector so a torn write falls back to the previous copy.
namespace {
uint32_t crc32(const uint8_t* d, size_t n) {
    uint32_t c = 0xFFFFFFFFu;
    for (size_t i = 0; i < n; ++i) {
        c ^= d[i];
        for (int k = 0; k < 8; ++k) c = (c >> 1) ^ (0xEDB88320u & (0u - (c & 1u)));
    }
    return ~c;
}
uint8_t gHdrHalf = 0;
}  // namespace

bool FlashSlotStorage::saveHeader(const uint8_t* d, size_t n) {
    uint8_t rec[64];
    if (n + 8 > sizeof rec) return false;
    const uint32_t crc = crc32(d, n), len = static_cast<uint32_t>(n);
    std::memcpy(rec, &crc, 4);
    std::memcpy(rec + 4, &len, 4);
    std::memcpy(rec + 8, d, n);
    gHdrHalf ^= 1;
    return flashUpdate(TELORO_OUTBOX_HDR + gHdrHalf * (TELORO_FLASH_SECTOR / 2), rec, n + 8);
}

bool FlashSlotStorage::loadHeader(uint8_t* d, size_t n) {
    // Take the valid copy; if both are valid the Outbox's own sequence
    // number decides, so prefer the one with the larger nextSeq field.
    uint8_t rec[2][64];
    bool ok[2] = {false, false};
    for (int h = 0; h < 2; ++h) {
        if (n + 8 > sizeof rec[h] || !flashRead(TELORO_OUTBOX_HDR + h * (TELORO_FLASH_SECTOR / 2), rec[h], n + 8))
            continue;
        uint32_t crc, len;
        std::memcpy(&crc, rec[h], 4);
        std::memcpy(&len, rec[h] + 4, 4);
        ok[h] = len == n && crc32(rec[h] + 8, n) == crc;
    }
    int pick = -1;
    if (ok[0] && ok[1]) {
        uint64_t s0, s1;  // Outbox::Header.nextSeq lives at offset 16 (after magic, head, count + padding)
        std::memcpy(&s0, rec[0] + 8 + 16, 8);
        std::memcpy(&s1, rec[1] + 8 + 16, 8);
        pick = s1 > s0 ? 1 : 0;
    } else if (ok[0] || ok[1]) {
        pick = ok[1] ? 1 : 0;
    }
    if (pick < 0) return false;
    gHdrHalf = static_cast<uint8_t>(pick);
    std::memcpy(d, rec[pick] + 8, n);
    return true;
}

// ---------------- crypto ----------------

MbedSha256::MbedSha256() { mbedtls_sha256_init(reinterpret_cast<mbedtls_sha256_context*>(ctx_)); }
MbedSha256::~MbedSha256() { mbedtls_sha256_free(reinterpret_cast<mbedtls_sha256_context*>(ctx_)); }
void MbedSha256::begin() { mbedtls_sha256_starts(reinterpret_cast<mbedtls_sha256_context*>(ctx_), 0); }
void MbedSha256::update(const uint8_t* d, size_t n) {
    mbedtls_sha256_update(reinterpret_cast<mbedtls_sha256_context*>(ctx_), d, n);
}
void MbedSha256::finish(uint8_t out[32]) { mbedtls_sha256_finish(reinterpret_cast<mbedtls_sha256_context*>(ctx_), out); }

bool MbedVerifier::verifyP256(const uint8_t pub[65], const uint8_t digest[32], const uint8_t* sig, size_t sigLen) {
    mbedtls_ecdsa_context ctx;
    mbedtls_ecdsa_init(&ctx);
    // mbedTLS 2.x field access; on 3.x use mbedtls_ecp_set_public_key().
    bool ok = mbedtls_ecp_group_load(&ctx.grp, MBEDTLS_ECP_DP_SECP256R1) == 0 &&
              mbedtls_ecp_point_read_binary(&ctx.grp, &ctx.Q, pub, 65) == 0 &&
              mbedtls_ecdsa_read_signature(&ctx, digest, 32, sig, sigLen) == 0;
    mbedtls_ecdsa_free(&ctx);
    return ok;
}

// ---------------- OTA flash and boot control ----------------

namespace {
uint32_t inactiveBase() {
    return teloro_bootloader_current() == 0 ? TELORO_IMAGE_B_ADDR : TELORO_IMAGE_A_ADDR;
}

struct BootRecord {
    uint32_t magic;
    uint32_t counter;  // newer record wins
    uint8_t active, trial, boots, pad;
    uint32_t crc;
};
constexpr uint32_t kBootMagic = 0x54424F54;  // "TBOT"
BootRecord gBoot{};

uint32_t bootCrc(const BootRecord& r) { return crc32(reinterpret_cast<const uint8_t*>(&r), offsetof(BootRecord, crc)); }

bool loadBoot() {
    BootRecord a{}, b{};
    flashRead(TELORO_BOOTREC_A, reinterpret_cast<uint8_t*>(&a), sizeof a);
    flashRead(TELORO_BOOTREC_B, reinterpret_cast<uint8_t*>(&b), sizeof b);
    const bool va = a.magic == kBootMagic && a.crc == bootCrc(a);
    const bool vb = b.magic == kBootMagic && b.crc == bootCrc(b);
    if (va && (!vb || a.counter >= b.counter)) gBoot = a;
    else if (vb) gBoot = b;
    else gBoot = BootRecord{kBootMagic, 0, static_cast<uint8_t>(teloro_bootloader_current()), 0, 0, 0, 0};
    return va || vb;
}

bool saveBoot() {
    gBoot.counter++;
    gBoot.crc = bootCrc(gBoot);
    const uint32_t addr = (gBoot.counter & 1) ? TELORO_BOOTREC_B : TELORO_BOOTREC_A;
    return flashErase(addr) && flashWrite(addr, reinterpret_cast<const uint8_t*>(&gBoot), sizeof gBoot);
}
}  // namespace

size_t FlashOta::capacity() { return TELORO_IMAGE_MAX; }

bool FlashOta::erase(size_t len) {
    const uint32_t base = inactiveBase();
    for (uint32_t off = 0; off < len; off += TELORO_FLASH_SECTOR)
        if (!flashErase(base + off)) return false;
    return true;
}

bool FlashOta::write(size_t off, const uint8_t* d, size_t n) {
    return off + n <= TELORO_IMAGE_MAX && flashWrite(inactiveBase() + off, d, n);
}

bool FlashOta::read(size_t off, uint8_t* d, size_t n) {
    return off + n <= TELORO_IMAGE_MAX && flashRead(inactiveBase() + off, d, n);
}

RtlBootControl::RtlBootControl() { loadBoot(); }

bool RtlBootControl::activateInactive() {
    const int next = 1 - teloro_bootloader_current();
    if (teloro_bootloader_select(next) != 0) return false;
    gBoot.active = static_cast<uint8_t>(next);
    gBoot.trial = 1;
    gBoot.boots = 0;
    return saveBoot();
}

bool RtlBootControl::trialPending() { return gBoot.trial != 0; }
uint8_t RtlBootControl::trialBoots() { return gBoot.boots; }

bool RtlBootControl::confirm() {
    gBoot.trial = 0;
    gBoot.boots = 0;
    return saveBoot();
}

bool RtlBootControl::rollback() {
    const int prev = 1 - teloro_bootloader_current();
    if (teloro_bootloader_select(prev) != 0) return false;
    gBoot.active = static_cast<uint8_t>(prev);
    gBoot.trial = 0;
    gBoot.boots = 0;
    return saveBoot();
}

void RtlBootControl::reboot() { sys_reset(); }

void RtlBootControl::countBoot() {
    if (gBoot.trial) {
        gBoot.boots++;
        saveBoot();
    }
}

// ---------------- provisioning ----------------

bool loadProvisioning(Provisioning& p) {
    if (!flashRead(TELORO_PROVISION_ADDR, reinterpret_cast<uint8_t*>(&p), sizeof p)) return false;
    // Erased flash reads 0xFF; a provisioned record starts with a printable ID.
    p.deviceId[sizeof p.deviceId - 1] = p.host[sizeof p.host - 1] = p.token[sizeof p.token - 1] = '\0';
    return p.deviceId[0] > ' ' && static_cast<unsigned char>(p.deviceId[0]) != 0xFF && p.token[0] != '\0';
}

}  // namespace teloro::rtl
