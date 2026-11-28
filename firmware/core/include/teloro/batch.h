// Teloro firmware SDK: telemetry samples and their wire encoding.
//
// Wire format (matches backend/internal/telemetry):
//   {"d":"<device>","s":<seq>,"m":[{"n":"temperature","v":23.4,"t":"2026-11-28T10:00:00.000Z"}, ...]}
// "v" carries numbers, "vb" booleans and "vs" text.
#pragma once

#include <cstddef>
#include <cstdint>

namespace teloro {

constexpr size_t kMaxNameLen = 64;
constexpr size_t kMaxTextLen = 64;

enum class SampleKind : uint8_t { Number, Bool, Text };

struct Sample {
    char name[kMaxNameLen + 1];
    SampleKind kind;
    double num;
    bool boolean;
    char text[kMaxTextLen + 1];
    uint32_t mono;  // monotonic ms when taken; converted to wall time at flush
};

// Same rule as the server: letter first, then letters, digits, _ . -; max 64.
bool validName(const char* name);

// Bounded string builder. Sets overflow() instead of writing past the end.
class Writer {
public:
    Writer(char* buf, size_t cap) : buf_(buf), cap_(cap) {
        if (cap_) buf_[0] = '\0';
    }
    Writer& raw(const char* s);
    Writer& raw(const char* s, size_t n);
    Writer& ch(char c);
    Writer& quoted(const char* s);  // JSON string with escaping
    Writer& u64(uint64_t v);
    Writer& number(double v);
    Writer& isoTime(uint64_t unixMs);
    // Cut back to n bytes and clear the overflow flag.
    void truncate(size_t n) {
        if (n < len_) len_ = n;
        if (cap_) buf_[len_] = '\0';
        overflow_ = false;
    }
    size_t len() const { return len_; }
    bool overflow() const { return overflow_; }
    const char* c_str() const { return buf_; }

private:
    char* buf_;
    size_t cap_;
    size_t len_ = 0;
    bool overflow_ = false;
};

// Encodes one sample as a JSON object. Returns false on overflow.
bool encodeSample(Writer& w, const Sample& s, uint64_t unixMs);

// Wraps stored sample objects (comma-separated) into a full batch body.
bool encodeBatch(Writer& w, const char* deviceId, uint64_t seq, const char* samplesJson, size_t samplesLen);

}  // namespace teloro
