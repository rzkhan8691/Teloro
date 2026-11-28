#include "teloro/ota_client.h"

#include <cstdio>
#include <cstring>

namespace teloro {

namespace {

bool writeAll(Socket& s, const char* d, size_t n) {
    while (n) {
        int w = s.write(reinterpret_cast<const uint8_t*>(d), n);
        if (w <= 0) return false;
        d += w;
        n -= static_cast<size_t>(w);
    }
    return true;
}

// Extracts "url":"..." from the check response.
bool urlOf(const char* j, size_t len, char* out, size_t cap) {
    const char* key = "\"url\":\"";
    const size_t kl = std::strlen(key);
    for (size_t i = 0; i + kl <= len; ++i) {
        if (std::memcmp(j + i, key, kl) != 0) continue;
        size_t p = i + kl, n = 0;
        while (p < len && j[p] != '"' && n + 1 < cap) out[n++] = j[p++];
        out[n] = '\0';
        return p < len && j[p] == '"' && out[0] == '/';
    }
    return false;
}

}  // namespace

int OtaClient::request(const char* method, const char* path, const char* body, size_t bodyLen, char* out, size_t cap,
                       size_t* outLen, bool (*sink)(void*, const uint8_t*, size_t), void* ctx) {
    if (!sock_.connect(cfg_.host, cfg_.port, cfg_.tls)) return -1;
    char head[1024];
    int n = std::snprintf(head, sizeof head,
                          "%s %s HTTP/1.1\r\nHost: %s\r\nAuthorization: Bearer %s\r\n"
                          "Content-Type: application/json\r\nContent-Length: %u\r\nConnection: close\r\n\r\n",
                          method, path, cfg_.host, cfg_.bearerToken, static_cast<unsigned>(bodyLen));
    if (n <= 0 || static_cast<size_t>(n) >= sizeof head || !writeAll(sock_, head, static_cast<size_t>(n)) ||
        (bodyLen && !writeAll(sock_, body, bodyLen))) {
        sock_.close();
        return -1;
    }
    // Read until the end of headers, then stream or copy the body.
    char buf[1024];
    size_t got = 0;
    const char* bodyStart = nullptr;
    while (!bodyStart && got < sizeof buf - 1) {
        int r = sock_.read(reinterpret_cast<uint8_t*>(buf + got), sizeof buf - 1 - got, cfg_.timeoutMs);
        if (r <= 0) break;
        got += static_cast<size_t>(r);
        buf[got] = '\0';
        if (const char* sep = std::strstr(buf, "\r\n\r\n")) bodyStart = sep + 4;
    }
    int status;
    const char* b;
    size_t blen;
    if (!bodyStart || !parseHttpResponse(buf, got, status, b, blen)) {
        sock_.close();
        return -1;
    }
    size_t total = 0;
    auto emit = [&](const uint8_t* d, size_t len) -> bool {
        if (!len) return true;
        if (sink) return sink(ctx, d, len);
        const size_t take = total + len > cap ? cap - total : len;
        std::memcpy(out + total, d, take);
        total += take;
        return true;
    };
    bool ok = emit(reinterpret_cast<const uint8_t*>(b), blen);
    uint8_t chunk[1024];
    for (;;) {
        if (!ok) break;
        int r = sock_.read(chunk, sizeof chunk, cfg_.timeoutMs);
        if (r <= 0) break;
        ok = emit(chunk, static_cast<size_t>(r));
    }
    sock_.close();
    if (outLen) *outLen = total;
    return ok ? status : -1;
}

bool OtaClient::report(const char* version, const char* status) {
    char body[96];
    int n = std::snprintf(body, sizeof body, "{\"version\":\"%s\",\"status\":\"%s\"}", version, status);
    if (n <= 0 || static_cast<size_t>(n) >= sizeof body) return false;
    return request("POST", "/v1/ota/report", body, static_cast<size_t>(n), nullptr, 0, nullptr, nullptr, nullptr) ==
           204;
}

OtaCheck OtaClient::checkAndApply() {
    if (updater_.state() == OtaState::Activated) return OtaCheck::Activated;  // waiting for reboot
    char resp[768];
    size_t len = 0;
    const int st = request("GET", "/v1/ota/check", nullptr, 0, resp, sizeof resp - 1, &len, nullptr, nullptr);
    if (st == 204) return OtaCheck::NoUpdate;
    if (st != 200) return OtaCheck::NetError;
    resp[len] = '\0';
    char url[96];
    if (!parseManifest(resp, len, manifest_) || !urlOf(resp, len, url, sizeof url)) return OtaCheck::NetError;

    if (std::strcmp(manifest_.version, updater_.runningVersion()) == 0) {
        // Already running the offered image: tell the cloud once it is
        // confirmed healthy (a trial image reports after its first ack).
        if (!updater_.trialPending()) report(manifest_.version, "installed");
        return OtaCheck::NoUpdate;
    }
    if (updater_.begin(manifest_) != OtaError::None) {
        report(manifest_.version, "failed");
        return OtaCheck::Rejected;
    }
    report(manifest_.version, "downloading");
    auto sink = [](void* c, const uint8_t* d, size_t n) {
        return static_cast<OtaUpdater*>(c)->write(d, n) == OtaError::None;
    };
    const int got = request("GET", url, nullptr, 0, nullptr, 0, nullptr, sink, &updater_);
    if (got != 200) {
        updater_.abort();
        return OtaCheck::NetError;  // download interrupted: retried on the next check
    }
    if (updater_.finish() != OtaError::None) {
        report(manifest_.version, "failed");
        return OtaCheck::Rejected;
    }
    return OtaCheck::Activated;
}

}  // namespace teloro
