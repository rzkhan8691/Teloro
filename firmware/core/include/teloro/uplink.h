// Teloro firmware SDK: uplink to the Teloro cloud.
#pragma once

#include <cstddef>
#include <cstdint>

#include "teloro/hal.h"

namespace teloro {

enum class SendResult : uint8_t {
    Ok,            // stored by the cloud; ack fields are valid
    Retry,         // network or server problem; keep the batch and retry later
    Unauthorized,  // activation token rejected (expired or revoked)
    Rejected,      // the cloud says the batch is invalid; retrying will not help
};

struct Ack {
    uint64_t seq = 0;        // the batch that was acknowledged
    uint64_t watermark = 0;  // every seq <= watermark is stored
    bool duplicate = false;
};

// Anything that can deliver a batch and return the cloud's ack. HttpUplink
// is the first implementation; an MQTT uplink implements the same contract.
class Uplink {
public:
    virtual ~Uplink() = default;
    virtual SendResult send(const char* body, size_t len, Ack& ack) = 0;
};

struct HttpConfig {
    const char* host;
    uint16_t port;
    bool tls;
    const char* bearerToken;  // device activation token
    uint32_t timeoutMs = 15000;
};

// Minimal HTTP/1.1 client over a Socket (one request per connection).
class HttpUplink : public Uplink {
public:
    HttpUplink(Socket& sock, const HttpConfig& cfg) : sock_(sock), cfg_(cfg) {}
    SendResult send(const char* body, size_t len, Ack& ack) override;
    int lastStatus() const { return lastStatus_; }

private:
    Socket& sock_;
    HttpConfig cfg_;
    int lastStatus_ = 0;
};

// Parses an HTTP response: status code and the start of the body.
// Exposed for tests. Returns false if the status line is malformed.
bool parseHttpResponse(const char* resp, size_t len, int& status, const char*& body, size_t& bodyLen);

// Parses {"ack":N,"dup":true,"wm":M}. Returns false if "ack" is missing.
bool parseAck(const char* json, size_t len, Ack& ack);

}  // namespace teloro
