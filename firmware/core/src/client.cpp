#include "teloro/client.h"

#include <cmath>
#include <cstring>

namespace teloro {

namespace {
constexpr size_t kSlotPayload = 480;   // fits Outbox's 512-byte slots
constexpr size_t kBodyCap = 640;
bool due(uint32_t now, uint32_t at) { return static_cast<int32_t>(now - at) >= 0; }
}  // namespace

bool Client::begin() {
    outbox_.begin();
    backoff_ = cfg_.minBackoffMs;
    nextAttempt_ = clock_.monoMillis();
    return true;
}

bool Client::enqueue(const Sample& s) {
    if (pending_ == kMaxPending) {
        if (!flush()) {
            // Cannot persist yet (clock not set): drop the oldest RAM sample.
            head_ = (head_ + 1) % kMaxPending;
            --pending_;
            ++stats_.samplesDroppedRam;
        }
    }
    queue_[(head_ + pending_) % kMaxPending] = s;
    ++pending_;
    ++stats_.samplesPublished;
    if (pending_ >= cfg_.samplesPerBatch) flush();
    return true;
}

static bool setName(Sample& s, const char* name) {
    if (!validName(name)) return false;
    std::strncpy(s.name, name, kMaxNameLen);
    s.name[kMaxNameLen] = '\0';
    return true;
}

bool Client::publish(const char* name, double value) {
    if (!std::isfinite(value)) return false;
    Sample s{};
    if (!setName(s, name)) return false;
    s.kind = SampleKind::Number;
    s.num = value;
    s.mono = clock_.monoMillis();
    return enqueue(s);
}

bool Client::publish(const char* name, bool value) {
    Sample s{};
    if (!setName(s, name)) return false;
    s.kind = SampleKind::Bool;
    s.boolean = value;
    s.mono = clock_.monoMillis();
    return enqueue(s);
}

bool Client::publish(const char* name, const char* text) {
    Sample s{};
    if (!text || !setName(s, name)) return false;
    s.kind = SampleKind::Text;
    std::strncpy(s.text, text, kMaxTextLen);
    s.text[kMaxTextLen] = '\0';
    s.mono = clock_.monoMillis();
    return enqueue(s);
}

bool Client::flush() {
    if (pending_ == 0) return true;
    if (!clock_.synced()) return false;  // keep in RAM until we can timestamp
    const uint64_t nowUnix = clock_.unixMillis();
    const uint32_t nowMono = clock_.monoMillis();
    while (pending_ > 0) {
        char buf[kSlotPayload];
        Writer w(buf, sizeof buf);
        size_t used = 0;
        while (used < pending_) {
            const Sample& s = queue_[(head_ + used) % kMaxPending];
            const size_t mark = w.len();
            if (used) w.ch(',');
            const uint64_t ts = nowUnix - (nowMono - s.mono);
            if (!encodeSample(w, s, ts)) {
                w.truncate(mark);  // did not fit: drop it from this batch
                break;
            }
            ++used;
        }
        if (used == 0) {  // a single sample larger than a slot: cannot happen with the length caps
            head_ = (head_ + 1) % kMaxPending;
            --pending_;
            continue;
        }
        if (outbox_.push(reinterpret_cast<const uint8_t*>(buf), w.len()) == 0) {
            ++stats_.batchesRefused;
            return false;  // outbox full: samples stay in RAM, nothing lost yet
        }
        ++stats_.batchesStored;
        head_ = (head_ + used) % kMaxPending;
        pending_ -= used;
    }
    return true;
}

void Client::trySend() {
    for (uint8_t i = 0; i < cfg_.maxSendsPerLoop && outbox_.size() > 0; ++i) {
        uint64_t seq;
        uint8_t payload[512];
        size_t plen;
        if (!outbox_.peek(seq, payload, sizeof payload, plen)) return;
        char body[kBodyCap];
        Writer w(body, sizeof body);
        if (!encodeBatch(w, cfg_.deviceId, seq, reinterpret_cast<const char*>(payload), plen)) {
            outbox_.ackUpTo(seq);  // corrupt or oversized slot; skip it
            ++stats_.batchesRejected;
            continue;
        }
        Ack ack;
        const SendResult r = uplink_.send(body, w.len(), ack);
        const uint32_t now = clock_.monoMillis();
        switch (r) {
            case SendResult::Ok:
                outbox_.ackUpTo(seq);
                ++stats_.batchesAcked;
                state_ = LinkState::Online;
                backoff_ = cfg_.minBackoffMs;
                if (!acked_) {
                    acked_ = true;
                    if (firstAckFn_) firstAckFn_(firstAckCtx_);
                }
                break;
            case SendResult::Rejected:
                outbox_.ackUpTo(seq);  // never block the queue on a poison batch
                ++stats_.batchesRejected;
                break;
            case SendResult::Unauthorized:
                state_ = LinkState::ActivationRejected;
                nextAttempt_ = now + cfg_.unauthorizedRetryMs;
                return;
            case SendResult::Retry:
                ++stats_.sendFailures;
                state_ = LinkState::Offline;
                nextAttempt_ = now + backoff_;
                backoff_ = backoff_ >= cfg_.maxBackoffMs / 2 ? cfg_.maxBackoffMs : backoff_ * 2;
                return;
        }
    }
}

void Client::loop() {
    const uint32_t now = clock_.monoMillis();
    if (pending_ > 0 && due(now, queue_[head_].mono + cfg_.flushIntervalMs)) flush();
    if (outbox_.size() > 0 && due(now, nextAttempt_)) trySend();
}

}  // namespace teloro
