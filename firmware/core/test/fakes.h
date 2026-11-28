#pragma once
#include <cstring>
#include <string>
#include <vector>

#include "teloro/hal.h"
#include "teloro/outbox.h"
#include "teloro/uplink.h"

struct FakeClock : teloro::Clock {
    uint64_t unixMs = 1795860000000ULL;  // 2026-11-28T10:00:00Z
    uint32_t mono = 1000;
    bool isSynced = true;
    uint64_t unixMillis() override { return unixMs; }
    uint32_t monoMillis() override { return mono; }
    bool synced() override { return isSynced; }
    void advance(uint32_t ms) {
        mono += ms;
        unixMs += ms;
    }
};

class MemStorage : public teloro::SlotStorage {
public:
    MemStorage(size_t slots, size_t size) : slots_(slots, std::vector<uint8_t>(size)), size_(size) {}
    size_t slotCount() const override { return slots_.size(); }
    size_t slotSize() const override { return size_; }
    bool write(size_t s, const uint8_t* d, size_t l) override {
        if (failWrites) return false;
        std::memcpy(slots_[s].data(), d, l);
        return true;
    }
    bool read(size_t s, uint8_t* d, size_t l) override {
        std::memcpy(d, slots_[s].data(), l);
        return true;
    }
    bool saveHeader(const uint8_t* d, size_t l) override {
        header_.assign(d, d + l);
        return true;
    }
    bool loadHeader(uint8_t* d, size_t l) override {
        if (header_.size() != l) return false;
        std::memcpy(d, header_.data(), l);
        return true;
    }
    bool failWrites = false;

private:
    std::vector<std::vector<uint8_t>> slots_;
    std::vector<uint8_t> header_;
    size_t size_;
};

// Uplink that behaves like the server: stores batches, acks, can be "down".
struct FakeUplink : teloro::Uplink {
    teloro::SendResult mode = teloro::SendResult::Ok;
    std::vector<std::string> received;
    int calls = 0;
    teloro::SendResult send(const char* body, size_t len, teloro::Ack& ack) override {
        ++calls;
        if (mode != teloro::SendResult::Ok) return mode;
        received.emplace_back(body, len);
        // Extract "s": value.
        const char* p = std::strstr(received.back().c_str(), "\"s\":");
        ack.seq = p ? std::strtoull(p + 4, nullptr, 10) : 0;
        ack.watermark = ack.seq;
        return teloro::SendResult::Ok;
    }
};
