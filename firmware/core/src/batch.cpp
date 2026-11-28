#include "teloro/batch.h"

#include <cmath>
#include <cstdio>
#include <cstring>

namespace teloro {

bool validName(const char* n) {
    if (!n) return false;
    size_t len = std::strlen(n);
    if (len == 0 || len > kMaxNameLen) return false;
    auto alpha = [](char c) { return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z'); };
    if (!alpha(n[0])) return false;
    for (size_t i = 1; i < len; ++i) {
        char c = n[i];
        if (!(alpha(c) || (c >= '0' && c <= '9') || c == '_' || c == '.' || c == '-')) return false;
    }
    return true;
}

Writer& Writer::raw(const char* s, size_t n) {
    if (overflow_) return *this;
    if (len_ + n + 1 > cap_) {
        overflow_ = true;
        return *this;
    }
    std::memcpy(buf_ + len_, s, n);
    len_ += n;
    buf_[len_] = '\0';
    return *this;
}

Writer& Writer::raw(const char* s) { return raw(s, std::strlen(s)); }

Writer& Writer::ch(char c) { return raw(&c, 1); }

Writer& Writer::quoted(const char* s) {
    ch('"');
    for (; *s; ++s) {
        unsigned char c = static_cast<unsigned char>(*s);
        switch (c) {
            case '"': raw("\\\""); break;
            case '\\': raw("\\\\"); break;
            case '\n': raw("\\n"); break;
            case '\r': raw("\\r"); break;
            case '\t': raw("\\t"); break;
            default:
                if (c < 0x20) {
                    char esc[7];
                    std::snprintf(esc, sizeof esc, "\\u%04x", c);
                    raw(esc);
                } else {
                    ch(static_cast<char>(c));
                }
        }
    }
    return ch('"');
}

Writer& Writer::u64(uint64_t v) {
    char tmp[21];
    size_t i = sizeof tmp;
    do {
        tmp[--i] = static_cast<char>('0' + v % 10);
        v /= 10;
    } while (v);
    return raw(tmp + i, sizeof tmp - i);
}

Writer& Writer::number(double v) {
    if (!std::isfinite(v)) return raw("null");  // server rejects; caller filters first
    char tmp[32];
    // Needs float printf support on newlib-nano targets (-u _printf_float).
    int n = std::snprintf(tmp, sizeof tmp, "%.10g", v);
    return raw(tmp, static_cast<size_t>(n));
}

// Civil-from-days (Howard Hinnant), valid for all dates after 1970.
static void civil(int64_t days, int& y, unsigned& m, unsigned& d) {
    days += 719468;
    const int64_t era = days / 146097;
    const unsigned doe = static_cast<unsigned>(days - era * 146097);
    const unsigned yoe = (doe - doe / 1460 + doe / 36524 - doe / 146096) / 365;
    const unsigned doy = doe - (365 * yoe + yoe / 4 - yoe / 100);
    const unsigned mp = (5 * doy + 2) / 153;
    d = doy - (153 * mp + 2) / 5 + 1;
    m = mp < 10 ? mp + 3 : mp - 9;
    y = static_cast<int>(yoe + era * 400 + (m <= 2));
}

Writer& Writer::isoTime(uint64_t ms) {
    const int64_t secs = static_cast<int64_t>(ms / 1000);
    int y;
    unsigned mo, d;
    civil(secs / 86400, y, mo, d);
    const unsigned sod = static_cast<unsigned>(secs % 86400);
    char tmp[32];
    int n = std::snprintf(tmp, sizeof tmp, "%04d-%02u-%02uT%02u:%02u:%02u.%03uZ", y, mo, d, sod / 3600,
                          (sod / 60) % 60, sod % 60, static_cast<unsigned>(ms % 1000));
    return raw(tmp, static_cast<size_t>(n));
}

bool encodeSample(Writer& w, const Sample& s, uint64_t unixMs) {
    w.raw("{\"n\":").quoted(s.name);
    switch (s.kind) {
        case SampleKind::Number: w.raw(",\"v\":").number(s.num); break;
        case SampleKind::Bool: w.raw(",\"vb\":").raw(s.boolean ? "true" : "false"); break;
        case SampleKind::Text: w.raw(",\"vs\":").quoted(s.text); break;
    }
    w.raw(",\"t\":\"").isoTime(unixMs).raw("\"}");
    return !w.overflow();
}

bool encodeBatch(Writer& w, const char* deviceId, uint64_t seq, const char* samples, size_t n) {
    w.raw("{\"d\":").quoted(deviceId).raw(",\"s\":").u64(seq).raw(",\"m\":[").raw(samples, n).raw("]}");
    return !w.overflow();
}

}  // namespace teloro
