#include <cstring>
#include <string>

#include "check.h"
#include "teloro/batch.h"
#include "teloro/uplink.h"

using namespace teloro;

int main() {
    CHECK(validName("temperature"));
    CHECK(validName("flow.rate_2-a"));
    CHECK(!validName("2flow"));
    CHECK(!validName(""));
    CHECK(!validName("has space"));

    char buf[256];
    Writer w(buf, sizeof buf);
    w.isoTime(1795860000123ULL);
    CHECK(std::string(buf) == "2026-11-28T10:00:00.123Z");

    Writer w2(buf, sizeof buf);
    Sample s{};
    std::strcpy(s.name, "note");
    s.kind = SampleKind::Text;
    std::strcpy(s.text, "say \"hi\"\n");
    CHECK(encodeSample(w2, s, 1795860000000ULL));
    CHECK(std::string(buf) == R"({"n":"note","vs":"say \"hi\"\n","t":"2026-11-28T10:00:00.000Z"})");

    Writer w3(buf, sizeof buf);
    Sample n{};
    std::strcpy(n.name, "flow");
    n.kind = SampleKind::Number;
    n.num = 12.5;
    CHECK(encodeSample(w3, n, 0));
    CHECK(std::string(buf) == R"({"n":"flow","v":12.5,"t":"1970-01-01T00:00:00.000Z"})");

    char small[8];
    Writer w4(small, sizeof small);
    w4.raw("0123456789");
    CHECK(w4.overflow() && w4.len() == 0);

    // HTTP + ack parsing.
    const char* resp = "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\n\r\n{\"ack\":7,\"dup\":true,\"wm\":7}\n";
    int status;
    const char* body;
    size_t blen;
    CHECK(parseHttpResponse(resp, std::strlen(resp), status, body, blen) && status == 200);
    Ack a;
    CHECK(parseAck(body, blen, a) && a.seq == 7 && a.watermark == 7 && a.duplicate);
    CHECK(!parseHttpResponse("garbage", 7, status, body, blen));
    TEST_MAIN_END("batch");
}
