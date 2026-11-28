#include "teloro/uplink.h"

#include <cstdio>
#include <cstring>

namespace teloro {

namespace {

const char* findn(const char* hay, size_t len, const char* needle) {
    const size_t n = std::strlen(needle);
    if (n == 0 || len < n) return nullptr;
    for (size_t i = 0; i + n <= len; ++i)
        if (std::memcmp(hay + i, needle, n) == 0) return hay + i;
    return nullptr;
}

bool readU64After(const char* json, size_t len, const char* key, uint64_t& out) {
    const char* p = findn(json, len, key);
    if (!p) return false;
    p += std::strlen(key);
    const char* end = json + len;
    while (p < end && (*p == ' ' || *p == ':')) ++p;
    if (p >= end || *p < '0' || *p > '9') return false;
    uint64_t v = 0;
    while (p < end && *p >= '0' && *p <= '9') v = v * 10 + static_cast<uint64_t>(*p++ - '0');
    out = v;
    return true;
}

bool writeAll(Socket& s, const char* data, size_t len) {
    while (len) {
        int n = s.write(reinterpret_cast<const uint8_t*>(data), len);
        if (n <= 0) return false;
        data += n;
        len -= static_cast<size_t>(n);
    }
    return true;
}

}  // namespace

bool parseHttpResponse(const char* r, size_t len, int& status, const char*& body, size_t& bodyLen) {
    if (len < 12 || std::memcmp(r, "HTTP/1.", 7) != 0 || r[8] != ' ') return false;
    status = 0;
    for (int i = 9; i < 12; ++i) {
        if (r[i] < '0' || r[i] > '9') return false;
        status = status * 10 + (r[i] - '0');
    }
    const char* sep = findn(r, len, "\r\n\r\n");
    if (sep) {
        body = sep + 4;
        bodyLen = len - static_cast<size_t>(body - r);
    } else {
        body = r + len;
        bodyLen = 0;
    }
    return true;
}

bool parseAck(const char* json, size_t len, Ack& ack) {
    if (!readU64After(json, len, "\"ack\"", ack.seq)) return false;
    readU64After(json, len, "\"wm\"", ack.watermark);
    ack.duplicate = findn(json, len, "\"dup\":true") != nullptr;
    return true;
}

SendResult HttpUplink::send(const char* body, size_t len, Ack& ack) {
    lastStatus_ = 0;
    if (!sock_.connect(cfg_.host, cfg_.port, cfg_.tls)) return SendResult::Retry;
    char head[1024];
    int n = std::snprintf(head, sizeof head,
                          "POST /v1/telemetry HTTP/1.1\r\n"
                          "Host: %s\r\n"
                          "Authorization: Bearer %s\r\n"
                          "Content-Type: application/json\r\n"
                          "Content-Length: %u\r\n"
                          "Connection: close\r\n\r\n",
                          cfg_.host, cfg_.bearerToken, static_cast<unsigned>(len));
    if (n <= 0 || static_cast<size_t>(n) >= sizeof head || !writeAll(sock_, head, static_cast<size_t>(n)) ||
        !writeAll(sock_, body, len)) {
        sock_.close();
        return SendResult::Retry;
    }
    char resp[768];
    size_t got = 0;
    while (got < sizeof resp - 1) {
        int r = sock_.read(reinterpret_cast<uint8_t*>(resp + got), sizeof resp - 1 - got, cfg_.timeoutMs);
        if (r <= 0) break;
        got += static_cast<size_t>(r);
    }
    sock_.close();
    resp[got] = '\0';
    int status;
    const char* b;
    size_t blen;
    if (!parseHttpResponse(resp, got, status, b, blen)) return SendResult::Retry;
    lastStatus_ = status;
    if (status == 200) return parseAck(b, blen, ack) ? SendResult::Ok : SendResult::Retry;
    if (status == 401 || status == 403) return SendResult::Unauthorized;
    if (status == 400 || status == 413) return SendResult::Rejected;
    return SendResult::Retry;  // 5xx, 429, anything unexpected
}

}  // namespace teloro
