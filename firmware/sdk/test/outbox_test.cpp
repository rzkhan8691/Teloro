// Host unit tests for the outbox. Run: cmake -S firmware/sdk -B build && cmake --build build && ctest --test-dir build
#include <cstdio>
#include <cstring>
#include <vector>

#include "teloro/outbox.h"

using namespace teloro;

// RAM-backed storage that survives "reboots" (new Outbox on same storage).
class MemStorage : public SlotStorage {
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

static int failures = 0;
#define CHECK(cond)                                                     \
    do {                                                                \
        if (!(cond)) {                                                  \
            std::printf("FAIL %s:%d: %s\n", __FILE__, __LINE__, #cond); \
            ++failures;                                                 \
        }                                                               \
    } while (0)

static uint64_t pushStr(Outbox& o, const char* s) {
    return o.push(reinterpret_cast<const uint8_t*>(s), std::strlen(s));
}

int main() {
    MemStorage st(4, 128);
    {
        Outbox o(st);
        CHECK(!o.begin());  // fresh storage
        CHECK(pushStr(o, "a") == 1);
        CHECK(pushStr(o, "b") == 2);
        CHECK(pushStr(o, "c") == 3);
    }
    // Simulated power cycle: state must survive.
    Outbox o(st);
    CHECK(o.begin());
    CHECK(o.size() == 3);
    uint64_t seq;
    uint8_t buf[64];
    size_t len;
    CHECK(o.peek(seq, buf, sizeof buf, len) && seq == 1 && len == 1 && buf[0] == 'a');

    o.ackUpTo(2);
    CHECK(o.size() == 1);
    CHECK(o.peek(seq, buf, sizeof buf, len) && seq == 3);

    // Fill to capacity; Reject policy must not lose data silently.
    CHECK(pushStr(o, "d") == 4);
    CHECK(pushStr(o, "e") == 5);
    CHECK(pushStr(o, "f") == 6);
    CHECK(pushStr(o, "g") == 0);
    CHECK(o.dropped() == 0 && o.size() == 4);

    // Failed flash write must not advance state.
    o.ackUpTo(3);
    st.failWrites = true;
    CHECK(pushStr(o, "x") == 0);
    st.failWrites = false;
    CHECK(pushStr(o, "h") == 7);

    // Overwrite policy counts drops.
    MemStorage st2(2, 64);
    Outbox ow(st2, FullPolicy::OverwriteOldest);
    ow.begin();
    pushStr(ow, "1");
    pushStr(ow, "2");
    pushStr(ow, "3");
    CHECK(ow.dropped() == 1 && ow.size() == 2);
    CHECK(ow.peek(seq, buf, sizeof buf, len) && seq == 2);

    if (failures == 0) std::printf("outbox: all tests passed\n");
    return failures == 0 ? 0 : 1;
}
