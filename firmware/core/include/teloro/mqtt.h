// Teloro firmware SDK: MQTT 3.1.1 uplink.
//
// Keeps one session open to the Teloro gateway and publishes each batch
// with QoS 1 to teloro/v1/{id}/telemetry. A batch counts as delivered only
// when the cloud's application ack for that seq arrives on
// teloro/v1/{id}/ack, which the gateway sends after the database write.
// (PUBACK alone only means the broker received the bytes.)
//
// No heap: all buffers are fixed members. Only the packets Teloro needs are
// implemented: CONNECT, SUBSCRIBE, PUBLISH (QoS 0/1 in, QoS 1 out),
// PUBACK, PINGREQ, DISCONNECT.
#pragma once

#include <cstddef>
#include <cstdint>

#include "teloro/hal.h"
#include "teloro/uplink.h"

namespace teloro {

struct MqttConfig {
    const char* host;
    uint16_t port;      // 1883, or 8883 with tls
    bool tls;
    const char* deviceId;  // also the MQTT client ID and username
    const char* token;     // device activation token (MQTT password)
    uint16_t keepaliveSec = 60;
    uint32_t timeoutMs = 10000;  // per packet exchange
};

class MqttUplink : public Uplink {
public:
    MqttUplink(Socket& sock, Clock& clock, const MqttConfig& cfg) : sock_(sock), clock_(clock), cfg_(cfg) {}
    SendResult send(const char* body, size_t len, Ack& ack) override;

    bool connected() const { return connected_; }
    // Sends DISCONNECT and closes the socket.
    void disconnect();
    // CONNACK return code of the last connect attempt (0 = accepted).
    uint8_t lastConnack() const { return connack_; }
    uint32_t sessions() const { return sessions_; }

    static constexpr size_t kTopicMax = 96;
    static constexpr size_t kRxMax = 256;

private:
    SendResult openSession();
    bool ping();
    bool writeAll(const uint8_t* d, size_t n);
    // Reads one packet into rx_ (body only). False on timeout, error or oversize.
    bool readPacket(uint8_t& type, uint32_t deadline);
    void drop();

    Socket& sock_;
    Clock& clock_;
    MqttConfig cfg_;
    bool connected_ = false;
    uint8_t connack_ = 0;
    uint16_t nextId_ = 1;
    uint32_t lastTx_ = 0;
    uint32_t sessions_ = 0;
    uint8_t in_[kRxMax + 8];
    size_t inLen_ = 0;
    uint8_t rx_[kRxMax];
    size_t rxLen_ = 0;
};

// Exposed for tests: encodes an MQTT remaining length, returns bytes used (1-4).
size_t mqttEncodeLength(size_t len, uint8_t out[4]);

}  // namespace teloro
