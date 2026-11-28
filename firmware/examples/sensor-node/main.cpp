// Example application: a sensor node that reports temperature, flow and a
// pump status. On the host it runs against the POSIX port; on the reference
// board the same logic runs in ports/rtl8721dm/app_main.cpp.
//
// Usage (host), all settings from the environment:
//   TELORO_HOST=localhost TELORO_PORT=8080 TELORO_DEVICE=dev-1
//   TELORO_TOKEN=<activation token> TELORO_SECONDS=30 ./sensor-node
#include <chrono>
#include <cmath>
#include <cstdio>
#include <cstdlib>
#include <string>
#include <thread>

#include "posix_port.h"
#include "teloro/client.h"

using namespace teloro;

static const char* env(const char* k, const char* def) {
    const char* v = std::getenv(k);
    return v && *v ? v : def;
}

int main() {
    const char* device = env("TELORO_DEVICE", "dev-1");
    const int seconds = std::atoi(env("TELORO_SECONDS", "30"));
    const int periodMs = std::atoi(env("TELORO_PERIOD_MS", "1000"));
    const std::string state = std::string(env("TELORO_STATE_DIR", ".")) + "/" + device;

    posix::PosixClock clock;
    posix::PosixSocket sock;
    posix::FileSlotStorage storage(state + ".outbox", 256, 512);
    Outbox outbox(storage);
    HttpConfig http{env("TELORO_HOST", "localhost"), static_cast<uint16_t>(std::atoi(env("TELORO_PORT", "8080"))),
                    false, env("TELORO_TOKEN", "")};
    HttpUplink uplink(sock, http);
    ClientConfig cfg;
    cfg.deviceId = device;
    cfg.samplesPerBatch = 6;
    cfg.flushIntervalMs = 3000;
    cfg.minBackoffMs = 500;
    cfg.maxBackoffMs = 4000;
    Client client(cfg, clock, outbox, uplink);
    client.begin();
    std::printf("sensor-node %s: %zu batches buffered from previous run\n", device, client.bufferedBatches());

    const auto start = std::chrono::steady_clock::now();
    int tick = 0;
    while (std::chrono::steady_clock::now() - start < std::chrono::seconds(seconds)) {
        const double t = tick * 0.1;
        client.publish("temperature", std::round((21.0 + 2.0 * std::sin(t)) * 100) / 100);
        client.publish("flow", std::round((42.0 + 6.0 * std::cos(t * 0.7)) * 100) / 100);
        client.publish("pump_on", tick % 20 < 15);
        ++tick;
        for (int i = 0; i < 10; ++i) {
            client.loop();
            std::this_thread::sleep_for(std::chrono::milliseconds(periodMs / 10));
        }
    }
    client.flush();
    for (int i = 0; i < 20 && client.bufferedBatches() > 0; ++i) {
        client.loop();
        std::this_thread::sleep_for(std::chrono::milliseconds(250));
    }
    const ClientStats& s = client.stats();
    std::printf("published=%llu stored=%llu acked=%llu failures=%llu buffered=%zu state=%d\n",
                static_cast<unsigned long long>(s.samplesPublished), static_cast<unsigned long long>(s.batchesStored),
                static_cast<unsigned long long>(s.batchesAcked), static_cast<unsigned long long>(s.sendFailures),
                client.bufferedBatches(), static_cast<int>(client.state()));
    return 0;
}
