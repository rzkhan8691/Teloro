#include "teloro/mqtt.h"

#include <cstdio>
#include <cstring>

namespace teloro {

namespace {

bool contains(const uint8_t* hay, size_t len, const char* needle) {
    const size_t n = std::strlen(needle);
    if (n == 0 || len < n) return false;
    for (size_t i = 0; i + n <= len; ++i)
        if (std::memcmp(hay + i, needle, n) == 0) return true;
    return false;
}

// The batch's own seq: {"d":"...","s":N,...}
bool batchSeq(const char* body, size_t len, uint64_t& seq) {
    static const char key[] = "\"s\":";
    for (size_t i = 0; i + sizeof key - 1 < len; ++i) {
        if (std::memcmp(body + i, key, sizeof key - 1) != 0) continue;
        size_t p = i + sizeof key - 1;
        if (p >= len || body[p] < '0' || body[p] > '9') return false;
        seq = 0;
        while (p < len && body[p] >= '0' && body[p] <= '9') seq = seq * 10 + static_cast<uint64_t>(body[p++] - '0');
        return true;
    }
    return false;
}

size_t putStr(uint8_t* out, const char* s, size_t n) {
    out[0] = static_cast<uint8_t>(n >> 8);
    out[1] = static_cast<uint8_t>(n);
    std::memcpy(out + 2, s, n);
    return n + 2;
}

}  // namespace

size_t mqttEncodeLength(size_t len, uint8_t out[4]) {
    size_t i = 0;
    do {
        uint8_t b = static_cast<uint8_t>(len % 128);
        len /= 128;
        if (len) b |= 0x80;
        out[i++] = b;
    } while (len && i < 4);
    return i;
}

bool MqttUplink::writeAll(const uint8_t* d, size_t n) {
    while (n) {
        int w = sock_.write(d, n);
        if (w <= 0) return false;
        d += w;
        n -= static_cast<size_t>(w);
    }
    lastTx_ = clock_.monoMillis();
    return true;
}

void MqttUplink::drop() {
    sock_.close();
    connected_ = false;
    inLen_ = 0;
}

void MqttUplink::disconnect() {
    if (connected_) {
        const uint8_t pk[2] = {0xE0, 0x00};
        writeAll(pk, 2);
    }
    drop();
}

bool MqttUplink::readPacket(uint8_t& type, uint32_t deadline) {
    for (;;) {
        // Try to parse a whole packet from the stream buffer.
        if (inLen_ >= 2) {
            size_t len = 0, mul = 1, i = 1;
            bool complete = false;
            for (; i < inLen_ && i <= 4; ++i) {
                len += (in_[i] & 0x7F) * mul;
                mul *= 128;
                if (!(in_[i] & 0x80)) {
                    complete = true;
                    ++i;
                    break;
                }
            }
            if (!complete && i > 4) return false;  // malformed
            if (complete) {
                if (len > kRxMax) return false;  // nothing Teloro sends is this big
                if (inLen_ >= i + len) {
                    type = in_[0];
                    std::memcpy(rx_, in_ + i, len);
                    rxLen_ = len;
                    inLen_ -= i + len;
                    std::memmove(in_, in_ + i + len, inLen_);
                    return true;
                }
            }
        }
        const int32_t left = static_cast<int32_t>(deadline - clock_.monoMillis());
        if (left <= 0) return false;
        int r = sock_.read(in_ + inLen_, sizeof in_ - inLen_, static_cast<uint32_t>(left));
        if (r <= 0) return false;
        inLen_ += static_cast<size_t>(r);
    }
}

SendResult MqttUplink::openSession() {
    drop();
    if (!sock_.connect(cfg_.host, cfg_.port, cfg_.tls)) return SendResult::Retry;
    ++sessions_;
    const size_t idLen = std::strlen(cfg_.deviceId), tokLen = std::strlen(cfg_.token);
    uint8_t vh[10] = {0, 4, 'M', 'Q', 'T', 'T', 4, 0xC2,  // v3.1.1; username, password, clean session
                      static_cast<uint8_t>(cfg_.keepaliveSec >> 8), static_cast<uint8_t>(cfg_.keepaliveSec)};
    const size_t rem = sizeof vh + 2 + idLen + 2 + idLen + 2 + tokLen;
    uint8_t hdr[5] = {0x10};
    const size_t hl = 1 + mqttEncodeLength(rem, hdr + 1);
    uint8_t lenbuf[2];
    auto str = [&](const char* s, size_t n) {
        lenbuf[0] = static_cast<uint8_t>(n >> 8);
        lenbuf[1] = static_cast<uint8_t>(n);
        return writeAll(lenbuf, 2) && writeAll(reinterpret_cast<const uint8_t*>(s), n);
    };
    if (!writeAll(hdr, hl) || !writeAll(vh, sizeof vh) || !str(cfg_.deviceId, idLen) || !str(cfg_.deviceId, idLen) ||
        !str(cfg_.token, tokLen)) {
        drop();
        return SendResult::Retry;
    }
    const uint32_t deadline = clock_.monoMillis() + cfg_.timeoutMs;
    uint8_t type;
    if (!readPacket(type, deadline) || type != 0x20 || rxLen_ < 2) {
        drop();
        return SendResult::Retry;
    }
    connack_ = rx_[1];
    if (connack_ == 4 || connack_ == 5) {  // bad credentials / not authorized
        drop();
        return SendResult::Unauthorized;
    }
    if (connack_ != 0) {
        drop();
        return SendResult::Retry;
    }
    // SUBSCRIBE to our ack topic.
    uint8_t sub[8 + kTopicMax];
    char topic[kTopicMax];
    const int tl = std::snprintf(topic, sizeof topic, "teloro/v1/%s/ack", cfg_.deviceId);
    if (tl <= 0 || static_cast<size_t>(tl) >= sizeof topic) {
        drop();
        return SendResult::Rejected;
    }
    uint16_t id = nextId_++;
    if (id == 0) id = nextId_++;
    size_t n = 0;
    sub[n++] = 0x82;
    sub[n++] = static_cast<uint8_t>(2 + 2 + tl + 1);
    sub[n++] = static_cast<uint8_t>(id >> 8);
    sub[n++] = static_cast<uint8_t>(id);
    n += putStr(sub + n, topic, static_cast<size_t>(tl));
    sub[n++] = 1;  // QoS 1
    if (!writeAll(sub, n)) {
        drop();
        return SendResult::Retry;
    }
    while (readPacket(type, deadline)) {
        if ((type & 0xF0) == 0x90) {
            if (rxLen_ < 3 || rx_[2] == 0x80) {
                drop();
                return SendResult::Unauthorized;
            }
            connected_ = true;
            return SendResult::Ok;
        }
    }
    drop();
    return SendResult::Retry;
}

bool MqttUplink::ping() {
    const uint8_t pk[2] = {0xC0, 0x00};
    if (!writeAll(pk, 2)) return false;
    const uint32_t deadline = clock_.monoMillis() + cfg_.timeoutMs;
    uint8_t type;
    while (readPacket(type, deadline))
        if (type == 0xD0) return true;
    return false;
}

SendResult MqttUplink::send(const char* body, size_t len, Ack& ack) {
    uint64_t seq = 0;
    if (!batchSeq(body, len, seq)) return SendResult::Rejected;
    // An idle session may have been dropped by NAT or the broker: check it.
    if (connected_ && static_cast<uint32_t>(clock_.monoMillis() - lastTx_) > cfg_.keepaliveSec * 500u && !ping()) drop();
    if (!connected_) {
        SendResult r = openSession();
        if (r != SendResult::Ok) return r;
    }
    char topic[kTopicMax];
    const int tl = std::snprintf(topic, sizeof topic, "teloro/v1/%s/telemetry", cfg_.deviceId);
    if (tl <= 0 || static_cast<size_t>(tl) >= sizeof topic) return SendResult::Rejected;
    uint16_t id = nextId_++;
    if (id == 0) id = nextId_++;
    uint8_t hdr[8 + kTopicMax];
    size_t n = 0;
    hdr[n++] = 0x32;  // PUBLISH, QoS 1
    n += mqttEncodeLength(2 + static_cast<size_t>(tl) + 2 + len, hdr + n);
    n += putStr(hdr + n, topic, static_cast<size_t>(tl));
    hdr[n++] = static_cast<uint8_t>(id >> 8);
    hdr[n++] = static_cast<uint8_t>(id);
    if (!writeAll(hdr, n) || !writeAll(reinterpret_cast<const uint8_t*>(body), len)) {
        drop();
        return SendResult::Retry;
    }
    const uint32_t deadline = clock_.monoMillis() + cfg_.timeoutMs;
    uint8_t type;
    while (readPacket(type, deadline)) {
        if ((type & 0xF0) != 0x30 || rxLen_ < 2) continue;  // PUBACK, PINGRESP, ...
        const size_t topicLen = static_cast<size_t>(rx_[0]) << 8 | rx_[1];
        size_t p = 2 + topicLen;
        if (type & 0x06) {  // QoS 1/2 delivery: acknowledge it
            if (p + 2 > rxLen_) continue;
            const uint8_t pa[4] = {0x40, 0x02, rx_[p], rx_[p + 1]};
            p += 2;
            if (!writeAll(pa, 4)) break;
        }
        if (p > rxLen_) continue;
        const uint8_t* pl = rx_ + p;
        const size_t pn = rxLen_ - p;
        Ack a;
        if (!parseAck(reinterpret_cast<const char*>(pl), pn, a) || a.seq != seq) continue;  // stale ack
        if (contains(pl, pn, "\"err\":\"rejected\"")) return SendResult::Rejected;
        if (contains(pl, pn, "\"err\"")) return SendResult::Retry;  // stored nothing; session stays up
        ack = a;
        return SendResult::Ok;
    }
    // No ack in time: the session state is unknown, start a fresh one.
    drop();
    return SendResult::Retry;
}

}  // namespace teloro
