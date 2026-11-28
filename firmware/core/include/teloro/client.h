// Teloro firmware SDK: the device client.
//
//   teloro::Client client(cfg, clock, outbox, uplink);
//   client.begin();
//   loop:
//     client.publish("temperature", 23.4);
//     client.publish("pump_on", true);
//     client.loop();   // call often; never blocks longer than one send
//
// Samples are grouped into batches and written to the flash outbox before
// any send attempt. Batches leave the outbox only when the cloud acks them,
// so power cuts and outages never lose data (up to outbox capacity).
#pragma once

#include <cstddef>
#include <cstdint>

#include "teloro/batch.h"
#include "teloro/hal.h"
#include "teloro/outbox.h"
#include "teloro/uplink.h"

namespace teloro {

struct ClientConfig {
    const char* deviceId;
    uint8_t samplesPerBatch = 8;          // flush when this many samples are pending
    uint32_t flushIntervalMs = 10000;     // or when the oldest pending sample is this old
    uint32_t minBackoffMs = 2000;
    uint32_t maxBackoffMs = 300000;       // 5 minutes
    uint32_t unauthorizedRetryMs = 3600000;  // 1 hour
    uint8_t maxSendsPerLoop = 4;          // drains backlog quickly after an outage
};

enum class LinkState : uint8_t { Starting, Online, Offline, ActivationRejected };

struct ClientStats {
    uint64_t samplesPublished = 0;
    uint64_t samplesDroppedRam = 0;   // RAM queue full before the clock was set
    uint64_t batchesStored = 0;       // written to the outbox
    uint64_t batchesRefused = 0;      // outbox full (Reject policy)
    uint64_t batchesAcked = 0;
    uint64_t batchesRejected = 0;     // invalid per the cloud; dropped
    uint64_t sendFailures = 0;
};

class Client {
public:
    static constexpr size_t kMaxPending = 32;

    Client(const ClientConfig& cfg, Clock& clock, Outbox& outbox, Uplink& uplink)
        : cfg_(cfg), clock_(clock), outbox_(outbox), uplink_(uplink) {}

    bool begin();

    bool publish(const char* name, double value);
    bool publish(const char* name, bool value);
    bool publish(const char* name, const char* text);
    // Avoid int -> bool overload surprises.
    bool publish(const char* name, int value) { return publish(name, static_cast<double>(value)); }

    void loop();
    // Flush pending samples to the outbox now (e.g. before deep sleep).
    bool flush();

    LinkState state() const { return state_; }
    const ClientStats& stats() const { return stats_; }
    size_t pendingSamples() const { return pending_; }
    size_t bufferedBatches() const { return outbox_.size(); }
    // Called once per boot after the first successful ack; OTA uses it to
    // confirm a trial image is healthy.
    void onFirstAck(void (*fn)(void*), void* ctx) { firstAckFn_ = fn; firstAckCtx_ = ctx; }

private:
    bool enqueue(const Sample& s);
    void trySend();

    ClientConfig cfg_;
    Clock& clock_;
    Outbox& outbox_;
    Uplink& uplink_;
    Sample queue_[kMaxPending];
    size_t head_ = 0, pending_ = 0;
    LinkState state_ = LinkState::Starting;
    ClientStats stats_;
    uint32_t nextAttempt_ = 0;
    uint32_t backoff_ = 0;
    bool acked_ = false;
    void (*firstAckFn_)(void*) = nullptr;
    void* firstAckCtx_ = nullptr;
};

}  // namespace teloro
