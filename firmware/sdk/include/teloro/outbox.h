// Teloro firmware SDK: store-and-forward outbox.
//
// Every telemetry batch is appended to the outbox (backed by flash) before
// any attempt to send it. A batch is removed only when the cloud acks its
// sequence number. If power is lost or the network is down, unsent batches
// survive and are replayed in order on the next connection.
//
// The outbox is a fixed-size ring of equal-size slots so it never fragments
// flash and has a predictable worst-case capacity. When full, the policy is
// to refuse new data (default, no silent loss) or to overwrite the oldest.
#pragma once

#include <cstddef>
#include <cstdint>

namespace teloro {

// Storage abstraction. Implement on top of the board's flash (LittleFS,
// raw sectors, FRAM, ...). A host implementation is used in unit tests.
class SlotStorage {
public:
    virtual ~SlotStorage() = default;
    virtual size_t slotCount() const = 0;
    virtual size_t slotSize() const = 0;
    virtual bool write(size_t slot, const uint8_t* data, size_t len) = 0;
    virtual bool read(size_t slot, uint8_t* data, size_t len) = 0;
    // Persist the ring header (head, tail, next seq) atomically.
    virtual bool saveHeader(const uint8_t* data, size_t len) = 0;
    virtual bool loadHeader(uint8_t* data, size_t len) = 0;
};

enum class FullPolicy { Reject, OverwriteOldest };

class Outbox {
public:
    explicit Outbox(SlotStorage& storage, FullPolicy policy = FullPolicy::Reject);

    // Restore state after boot. Returns false if storage is unreadable,
    // in which case the outbox starts empty.
    bool begin();

    // Append a payload. Returns the assigned sequence number, or 0 if the
    // outbox is full under the Reject policy or the payload is too large.
    uint64_t push(const uint8_t* payload, size_t len);

    // Peek the oldest unacked batch. Returns false if empty.
    bool peek(uint64_t& seq, uint8_t* out, size_t cap, size_t& len);

    // Remove every batch with sequence <= seq (cloud watermark ack).
    void ackUpTo(uint64_t seq);

    size_t size() const { return count_; }
    size_t capacity() const { return storage_.slotCount(); }
    uint64_t dropped() const { return dropped_; }

private:
    struct Header {
        uint32_t magic;
        uint32_t head;   // oldest slot
        uint32_t count;
        uint64_t nextSeq;
        uint64_t dropped;
    };
    bool persist();

    SlotStorage& storage_;
    FullPolicy policy_;
    size_t head_ = 0;
    size_t count_ = 0;
    uint64_t nextSeq_ = 1;
    uint64_t dropped_ = 0;
};

}  // namespace teloro
