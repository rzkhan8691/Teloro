// Fleet simulator: runs N virtual devices in one process, each using the
// real firmware SDK (Client, Outbox, HttpUplink, OtaUpdater, OtaClient)
// against a real teloro-ingest server. Only the hardware is simulated:
// flash is RAM, reboots are simulated, sensors are synthetic.
//
// Usage: fleet-sim <tokens.csv> <fw.pub.hex> [options via env]
//   SIM_HOST, SIM_PORT          server (default 127.0.0.1:8080)
//   SIM_SECONDS                 run time (default 60)
//   SIM_SAMPLE_MS               per-device sample period (default 2000)
//   SIM_OTA_CHECK_MS            per-device OTA check period (default 5000)
//   SIM_BAD_IMAGE_PCT           % of devices on which the new image crashes (default 0)
//   SIM_VERSION                 running firmware version (default 2.3.1)
//   SIM_TRANSPORT               http (default) or mqtt for telemetry; OTA always uses HTTPS
//   SIM_MQTT_PORT               MQTT port (default 1883)
#include <algorithm>
#include <chrono>
#include <cmath>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <fstream>
#include <map>
#include <memory>
#include <random>
#include <sstream>
#include <string>
#include <thread>
#include <vector>

#include "posix_port.h"
#include "teloro/client.h"
#include "teloro/mqtt.h"
#include "teloro/ota.h"
#include "teloro/ota_client.h"

using namespace teloro;

namespace {

const char* env(const char* k, const char* d) {
    const char* v = std::getenv(k);
    return v && *v ? v : d;
}

class RamSlots : public SlotStorage {
public:
    RamSlots() : data_(64 * 512) {}
    size_t slotCount() const override { return 64; }
    size_t slotSize() const override { return 512; }
    bool write(size_t s, const uint8_t* d, size_t n) override { return std::memcpy(&data_[s * 512], d, n), true; }
    bool read(size_t s, uint8_t* d, size_t n) override { return std::memcpy(d, &data_[s * 512], n), true; }
    bool saveHeader(const uint8_t* d, size_t n) override { return hdr_.assign(d, d + n), true; }
    bool loadHeader(uint8_t* d, size_t n) override {
        if (hdr_.size() != n) return false;
        std::memcpy(d, hdr_.data(), n);
        return true;
    }

private:
    std::vector<uint8_t> data_, hdr_;
};

class RamOtaFlash : public OtaFlash {
public:
    size_t capacity() override { return 1 << 20; }
    bool erase(size_t n) override { return img_.assign(n, 0xFF), true; }
    bool write(size_t off, const uint8_t* d, size_t n) override {
        if (off + n > img_.size()) return false;
        std::memcpy(&img_[off], d, n);
        return true;
    }
    bool read(size_t off, uint8_t* d, size_t n) override {
        if (off + n > img_.size()) return false;
        std::memcpy(d, &img_[off], n);
        return true;
    }

private:
    std::vector<uint8_t> img_;
};

class SimBoot : public BootControl {
public:
    bool activateInactive() override { return trial = true, boots = 0, true; }
    bool trialPending() override { return trial; }
    uint8_t trialBoots() override { return boots; }
    bool confirm() override { return trial = false, true; }
    bool rollback() override { return trial = false, rolledBack = true, true; }
    void reboot() override { rebootRequested = true; }
    bool trial = false, rolledBack = false, rebootRequested = false;
    uint8_t boots = 0;
};

struct Shared {
    posix::PosixClock clock;
    posix::OpenSslSha256 sha;
    posix::OpenSslVerifier verifier;
    uint8_t key[65];
};

struct Device {
    std::string id, token, version, attempted;
    bool badImage = false;    // the new image crashes on this unit
    bool crashed = false;     // currently boot-looping on a bad image
    RamSlots slots;
    posix::PosixSocket sock;
    posix::PosixSocket mqttSock;
    HttpConfig http{};
    MqttConfig mqttCfg{};
    bool useMqtt = false;
    std::unique_ptr<Outbox> outbox;
    std::unique_ptr<Uplink> uplink;
    std::unique_ptr<Client> client;
    RamOtaFlash otaFlash;
    SimBoot boot;
    std::unique_ptr<OtaUpdater> updater;
    std::unique_ptr<OtaClient> otaClient;
    bool confirmedReported = true;
    uint32_t nextSample = 0, nextOta = 0;
    double phase = 0;
    int reboots = 0;
    ClientStats total{};  // accumulated across reboots

    void boot_(Shared& sh) {
        if (client) accumulate();
        outbox = std::make_unique<Outbox>(slots);
        if (useMqtt)
            uplink = std::make_unique<MqttUplink>(mqttSock, sh.clock, mqttCfg);
        else
            uplink = std::make_unique<HttpUplink>(sock, http);
        ClientConfig cfg;
        cfg.deviceId = id.c_str();
        cfg.samplesPerBatch = 6;
        cfg.flushIntervalMs = 5000;
        cfg.minBackoffMs = 1000;
        cfg.maxBackoffMs = 8000;
        client = std::make_unique<Client>(cfg, sh.clock, *outbox, *uplink);
        updater = std::make_unique<OtaUpdater>(otaFlash, boot, sh.sha, sh.verifier, sh.key, version.c_str());
        otaClient = std::make_unique<OtaClient>(sock, http, *updater);
        client->onFirstAck([](void* d) { static_cast<Device*>(d)->onHealthy(); }, this);
        client->begin();
    }
    void onHealthy() {
        if (boot.trialPending()) {
            updater->confirmHealthy();
            confirmedReported = false;  // report on the next OTA tick
        }
    }
    void accumulate() {
        const ClientStats& s = client->stats();
        total.samplesPublished += s.samplesPublished;
        total.batchesStored += s.batchesStored;
        total.batchesAcked += s.batchesAcked;
        total.sendFailures += s.sendFailures;
        total.samplesDroppedRam += s.samplesDroppedRam;
        total.batchesRefused += s.batchesRefused;
    }
};

}  // namespace

int main(int argc, char** argv) {
    if (argc < 3) {
        std::fprintf(stderr, "usage: fleet-sim <tokens.csv> <fw.pub.hex>\n");
        return 2;
    }
    Shared sh;
    {
        std::ifstream kf(argv[2]);
        std::string hex;
        kf >> hex;
        if (hex.size() != 130) return std::fprintf(stderr, "bad key file\n"), 1;
        for (int i = 0; i < 65; ++i) sh.key[i] = static_cast<uint8_t>(std::stoi(hex.substr(2 * i, 2), nullptr, 16));
    }
    const std::string host = env("SIM_HOST", "127.0.0.1");
    const uint16_t port = static_cast<uint16_t>(std::atoi(env("SIM_PORT", "8080")));
    const int seconds = std::atoi(env("SIM_SECONDS", "60"));
    const uint32_t sampleMs = static_cast<uint32_t>(std::atoi(env("SIM_SAMPLE_MS", "2000")));
    const uint32_t otaMs = static_cast<uint32_t>(std::atoi(env("SIM_OTA_CHECK_MS", "5000")));
    const int badPct = std::atoi(env("SIM_BAD_IMAGE_PCT", "0"));
    const bool useMqtt = std::strcmp(env("SIM_TRANSPORT", "http"), "mqtt") == 0;
    const uint16_t mqttPort = static_cast<uint16_t>(std::atoi(env("SIM_MQTT_PORT", "1883")));
    std::mt19937 rng(42);

    std::vector<std::unique_ptr<Device>> fleet;
    std::ifstream tf(argv[1]);
    for (std::string line; std::getline(tf, line);) {
        auto comma = line.find(',');
        if (comma == std::string::npos) continue;
        auto d = std::make_unique<Device>();
        d->id = line.substr(0, comma);
        d->token = line.substr(comma + 1);
        d->version = env("SIM_VERSION", "2.3.1");
        d->badImage = static_cast<int>(rng() % 100) < badPct;
        d->phase = (rng() % 628) / 100.0;
        fleet.push_back(std::move(d));
    }
    const uint32_t t0 = sh.clock.monoMillis();
    for (size_t i = 0; i < fleet.size(); ++i) {
        Device& d = *fleet[i];
        d.http = HttpConfig{host.c_str(), port, false, d.token.c_str(), 3000};
        d.useMqtt = useMqtt;
        d.mqttCfg = MqttConfig{host.c_str(), mqttPort, false, d.id.c_str(), d.token.c_str(), 60, 3000};
        d.boot_(sh);
        d.nextSample = t0 + static_cast<uint32_t>(rng() % sampleMs);
        d.nextOta = t0 + static_cast<uint32_t>(rng() % otaMs);
    }
    std::printf("fleet-sim: %zu devices over %s, %d%% with a crashing new image, %ds\n", fleet.size(),
                useMqtt ? "MQTT" : "HTTP", badPct, seconds);

    auto due = [](uint32_t now, uint32_t at) { return static_cast<int32_t>(now - at) >= 0; };
    const auto start = std::chrono::steady_clock::now();
    int lastReport = -1;
    while (std::chrono::steady_clock::now() - start < std::chrono::seconds(seconds)) {
        const uint32_t now = sh.clock.monoMillis();
        for (auto& dp : fleet) {
            Device& d = *dp;
            if (d.crashed) {  // boot loop on a bad image: bootloader + OtaUpdater::onBoot decide
                d.boot.boots++;
                d.updater->onBoot();
                if (d.boot.rebootRequested) {  // rolled back to the previous image
                    d.boot.rebootRequested = false;
                    d.crashed = false;
                    d.boot_(sh);
                    d.otaClient->report(d.attempted.c_str(), "rolled_back");
                }
                continue;
            }
            if (due(now, d.nextSample)) {
                d.nextSample = now + sampleMs;
                const double t = now / 10000.0 + d.phase;
                d.client->publish("temperature", std::round((21 + 2 * std::sin(t)) * 100) / 100);
                d.client->publish("flow", std::round((42 + 6 * std::cos(t * 0.7)) * 100) / 100);
            }
            d.client->loop();
            if (due(now, d.nextOta)) {
                d.nextOta = now + otaMs;
                if (!d.confirmedReported) {
                    d.confirmedReported = d.otaClient->report(d.version.c_str(), "installed");
                    continue;
                }
                if (d.otaClient->checkAndApply() == OtaCheck::Activated) {
                    d.attempted = d.otaClient->offered().version;
                    d.client->flush();  // persist RAM samples before reboot
                    ++d.reboots;
                    if (d.badImage) {
                        d.crashed = true;  // new image never comes up
                    } else {
                        d.version = d.attempted;
                        d.boot.boots = 1;
                        d.boot_(sh);  // reboot into the new image (outbox survives)
                    }
                }
            }
        }
        const int el = static_cast<int>(std::chrono::duration_cast<std::chrono::seconds>(std::chrono::steady_clock::now() - start).count());
        if (el % 10 == 0 && el != lastReport) {
            lastReport = el;
            size_t buffered = 0, online = 0;
            for (auto& d : fleet) {
                buffered += d->client->bufferedBatches();
                online += d->client->state() == LinkState::Online;
            }
            std::printf("t=%3ds online=%zu buffered_batches=%zu\n", el, online, buffered);
            std::fflush(stdout);
        }
        std::this_thread::sleep_for(std::chrono::milliseconds(20));
    }
    // Drain: stop sampling, flush and give buffered data a chance to go out.
    for (int i = 0; i < 100; ++i) {
        size_t buffered = 0;
        for (auto& d : fleet) {
            if (d->crashed) continue;
            d->client->flush();
            d->client->loop();
            buffered += d->client->bufferedBatches();
        }
        if (!buffered) break;
        std::this_thread::sleep_for(std::chrono::milliseconds(200));
    }
    ClientStats sum{};
    size_t buffered = 0, crashed = 0;
    std::map<std::string, int> versions;
    for (auto& d : fleet) {
        d->accumulate();
        d->client.reset();
        sum.samplesPublished += d->total.samplesPublished;
        sum.batchesStored += d->total.batchesStored;
        sum.batchesAcked += d->total.batchesAcked;
        sum.sendFailures += d->total.sendFailures;
        sum.samplesDroppedRam += d->total.samplesDroppedRam;
        sum.batchesRefused += d->total.batchesRefused;
        buffered += d->outbox->size();
        crashed += d->crashed;
        versions[d->version]++;
    }
    std::printf("RESULT devices=%zu samples=%llu batches_created=%llu batches_acked=%llu still_buffered=%zu "
                "send_failures=%llu ram_drops=%llu outbox_full=%llu stuck_crashed=%zu\n",
                fleet.size(), (unsigned long long)sum.samplesPublished, (unsigned long long)sum.batchesStored,
                (unsigned long long)sum.batchesAcked, buffered, (unsigned long long)sum.sendFailures,
                (unsigned long long)sum.samplesDroppedRam, (unsigned long long)sum.batchesRefused, crashed);
    std::printf("RESULT versions:");
    for (auto& [v, n] : versions) std::printf(" %s=%d", v.c_str(), n);
    std::printf("\n");
    return 0;
}
