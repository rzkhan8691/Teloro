#include "teloro/outbox.h"

#include <cstring>

namespace teloro {

namespace {
constexpr uint32_t kMagic = 0x54454C31;  // "TEL1"
// Slot layout: [u64 seq][u16 len][payload...]
constexpr size_t kSlotHeader = sizeof(uint64_t) + sizeof(uint16_t);
}  // namespace

Outbox::Outbox(SlotStorage& storage, FullPolicy policy) : storage_(storage), policy_(policy) {}

bool Outbox::begin() {
    Header h{};
    if (!storage_.loadHeader(reinterpret_cast<uint8_t*>(&h), sizeof h) || h.magic != kMagic ||
        h.head >= storage_.slotCount() || h.count > storage_.slotCount()) {
        head_ = 0;
        count_ = 0;
        nextSeq_ = 1;
        dropped_ = 0;
        persist();
        return false;
    }
    head_ = h.head;
    count_ = h.count;
    nextSeq_ = h.nextSeq;
    dropped_ = h.dropped;
    return true;
}

bool Outbox::persist() {
    Header h{kMagic, static_cast<uint32_t>(head_), static_cast<uint32_t>(count_), nextSeq_, dropped_};
    return storage_.saveHeader(reinterpret_cast<const uint8_t*>(&h), sizeof h);
}

uint64_t Outbox::push(const uint8_t* payload, size_t len) {
    const size_t n = storage_.slotCount();
    if (len + kSlotHeader > storage_.slotSize() || len > 0xFFFF) return 0;
    if (count_ == n) {
        if (policy_ == FullPolicy::Reject) return 0;
        head_ = (head_ + 1) % n;  // overwrite oldest
        --count_;
        ++dropped_;
    }
    const size_t slot = (head_ + count_) % n;
    uint8_t buf[kSlotHeader];
    const uint64_t seq = nextSeq_;
    const uint16_t l = static_cast<uint16_t>(len);
    std::memcpy(buf, &seq, sizeof seq);
    std::memcpy(buf + sizeof seq, &l, sizeof l);
    // Write the slot fully before publishing it in the header, so a power
    // cut mid-write leaves the previous consistent state.
    uint8_t tmp[512];
    if (storage_.slotSize() > sizeof tmp) return 0;
    std::memcpy(tmp, buf, kSlotHeader);
    std::memcpy(tmp + kSlotHeader, payload, len);
    if (!storage_.write(slot, tmp, kSlotHeader + len)) return 0;
    ++count_;
    ++nextSeq_;
    if (!persist()) {
        --count_;
        --nextSeq_;
        return 0;
    }
    return seq;
}

bool Outbox::peek(uint64_t& seq, uint8_t* out, size_t cap, size_t& len) {
    if (count_ == 0) return false;
    uint8_t tmp[512];
    const size_t ss = storage_.slotSize();
    if (ss > sizeof tmp || !storage_.read(head_, tmp, ss)) return false;
    uint16_t l;
    std::memcpy(&seq, tmp, sizeof seq);
    std::memcpy(&l, tmp + sizeof seq, sizeof l);
    if (l > cap || l + kSlotHeader > ss) return false;
    std::memcpy(out, tmp + kSlotHeader, l);
    len = l;
    return true;
}

void Outbox::ackUpTo(uint64_t ackSeq) {
    bool changed = false;
    while (count_ > 0) {
        uint8_t tmp[sizeof(uint64_t)];
        if (!storage_.read(head_, tmp, sizeof tmp)) break;
        uint64_t seq;
        std::memcpy(&seq, tmp, sizeof seq);
        if (seq > ackSeq) break;
        head_ = (head_ + 1) % storage_.slotCount();
        --count_;
        changed = true;
    }
    if (changed) persist();
}

}  // namespace teloro
