#include <string>

#include "check.h"
#include "fakes.h"
#include "teloro/client.h"

using namespace teloro;

static bool firstAck = false;

int main() {
    FakeClock clock;
    MemStorage storage(64, 512);
    Outbox outbox(storage);
    FakeUplink up;
    ClientConfig cfg;
    cfg.deviceId = "dev-1";
    cfg.samplesPerBatch = 4;
    Client c(cfg, clock, outbox, up);
    c.onFirstAck([](void*) { firstAck = true; }, nullptr);
    c.begin();

    // Normal operation: 8 samples -> 2 batches -> both acked.
    for (int i = 0; i < 8; ++i) {
        CHECK(c.publish("temperature", 20.0 + i));
        clock.advance(100);
    }
    c.loop();
    CHECK(up.received.size() == 2);
    CHECK(c.bufferedBatches() == 0);
    CHECK(c.state() == LinkState::Online);
    CHECK(firstAck);
    CHECK(up.received[0].find("{\"d\":\"dev-1\",\"s\":1,\"m\":[{\"n\":\"temperature\",\"v\":20") == 0);

    // Outage: data is buffered, nothing lost, backoff applies.
    up.mode = SendResult::Retry;
    for (int i = 0; i < 40; ++i) {
        c.publish("flow", 1.0 * i);
        c.publish("pump_on", i % 2 == 0);
        clock.advance(500);
        c.loop();
    }
    CHECK(c.state() == LinkState::Offline);
    CHECK(c.bufferedBatches() == 20);
    const int callsDuringOutage = up.calls;
    CHECK(callsDuringOutage < 20);  // backoff, not hammering

    // Recovery: everything is replayed in order.
    up.mode = SendResult::Ok;
    for (int i = 0; i < 200 && c.bufferedBatches() > 0; ++i) {
        clock.advance(60000);
        c.loop();
    }
    CHECK(c.bufferedBatches() == 0);
    CHECK(up.received.size() == 22);
    for (size_t i = 0; i < up.received.size(); ++i) {
        std::string want = "\"s\":" + std::to_string(i + 1) + ",";
        CHECK(up.received[i].find(want) != std::string::npos);
    }

    // Power cut with unsent data: a new client on the same storage resumes.
    up.mode = SendResult::Retry;
    for (int i = 0; i < 8; ++i) c.publish("level", 3.0);
    c.loop();
    CHECK(c.bufferedBatches() == 2);
    {
        Outbox outbox2(storage);
        FakeUplink up2;
        Client c2(cfg, clock, outbox2, up2);
        c2.begin();
        CHECK(c2.bufferedBatches() == 2);
        clock.advance(1000);
        c2.loop();
        CHECK(up2.received.size() == 2);
        CHECK(up2.received[0].find("\"s\":23,") != std::string::npos);
    }

    // Activation rejected: data is kept, sends pause for an hour.
    {
        MemStorage st(8, 512);
        Outbox ob(st);
        FakeUplink u;
        u.mode = SendResult::Unauthorized;
        Client c3(cfg, clock, ob, u);
        c3.begin();
        for (int i = 0; i < 4; ++i) c3.publish("x", 1.0);
        c3.loop();
        CHECK(c3.state() == LinkState::ActivationRejected);
        CHECK(c3.bufferedBatches() == 1);
        int calls = u.calls;
        clock.advance(60000);
        c3.loop();
        CHECK(u.calls == calls);
    }

    // Clock not set: samples wait in RAM, then flush with correct times.
    {
        MemStorage st(8, 512);
        Outbox ob(st);
        FakeUplink u;
        FakeClock clk;
        clk.isSynced = false;
        Client c4(cfg, clk, ob, u);
        c4.begin();
        for (int i = 0; i < 6; ++i) c4.publish("t", 1.0 * i);
        c4.loop();
        CHECK(c4.pendingSamples() == 6 && c4.bufferedBatches() == 0);
        clk.isSynced = true;
        clk.advance(20000);
        c4.loop();
        CHECK(c4.pendingSamples() == 0 && u.received.size() == 1);
    }

    // Invalid inputs are refused.
    CHECK(!c.publish("bad name", 1.0));
    CHECK(!c.publish("nan", __builtin_nan("")));
    TEST_MAIN_END("client");
}
