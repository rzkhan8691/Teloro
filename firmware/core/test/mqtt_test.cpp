#include <deque>
#include <string>
#include <vector>

#include "check.h"
#include "fakes.h"
#include "teloro/mqtt.h"

using namespace teloro;

// A tiny broker on the other end of the socket, speaking just enough MQTT.
struct FakeBroker : Socket {
    enum class Reply { Ok, Retry, Rejected, StaleThenOk, Silent };
    Reply reply = Reply::Ok;
    uint8_t connackCode = 0;
    bool open = false, refuseConnect = false;
    int connects = 0, publishes = 0, pings = 0, pubacksFromDevice = 0;
    std::string user, pass, clientId, lastPayload;
    std::vector<uint8_t> in;
    std::deque<uint8_t> out;

    bool connect(const char*, uint16_t, bool) override {
        if (refuseConnect) return false;
        ++connects;
        open = true;
        in.clear();
        out.clear();
        return true;
    }
    void close() override { open = false; }
    int read(uint8_t* b, size_t cap, uint32_t) override {
        if (!open || out.empty()) return -1;
        size_t n = 0;
        while (n < cap && !out.empty()) b[n++] = out.front(), out.pop_front();
        return static_cast<int>(n);
    }
    int write(const uint8_t* d, size_t n) override {
        if (!open) return -1;
        in.insert(in.end(), d, d + n);
        while (parse()) {
        }
        return static_cast<int>(n);
    }
    void send(std::vector<uint8_t> pk) { out.insert(out.end(), pk.begin(), pk.end()); }
    void publishAck(const std::string& json) {
        std::string topic = "teloro/v1/" + user + "/ack";
        std::vector<uint8_t> pk = {0x30, static_cast<uint8_t>(2 + topic.size() + json.size()), 0,
                                   static_cast<uint8_t>(topic.size())};
        pk.insert(pk.end(), topic.begin(), topic.end());
        pk.insert(pk.end(), json.begin(), json.end());
        send(pk);
    }
    static std::string str(const std::vector<uint8_t>& b, size_t& p) {
        size_t n = b[p] << 8 | b[p + 1];
        std::string s(b.begin() + p + 2, b.begin() + p + 2 + n);
        p += 2 + n;
        return s;
    }
    bool parse() {
        if (in.size() < 2) return false;
        size_t len = 0, mul = 1, i = 1;
        for (;; ++i) {
            if (i >= in.size()) return false;
            len += (in[i] & 0x7F) * mul;
            mul *= 128;
            if (!(in[i] & 0x80)) break;
        }
        ++i;
        if (in.size() < i + len) return false;
        const uint8_t type = in[0];
        std::vector<uint8_t> body(in.begin() + i, in.begin() + i + len);
        in.erase(in.begin(), in.begin() + i + len);
        size_t p = 10;
        switch (type & 0xF0) {
            case 0x10:
                clientId = str(body, p);
                user = str(body, p);
                pass = str(body, p);
                send({0x20, 2, 0, connackCode});
                break;
            case 0x80:
                send({0x90, 3, body[0], body[1], 1});
                break;
            case 0x40:
                ++pubacksFromDevice;
                break;
            case 0xC0:
                ++pings;
                send({0xD0, 0});
                break;
            case 0x30: {
                ++publishes;
                size_t q = 0;
                std::string topic = str(body, q);
                send({0x40, 2, body[q], body[q + 1]});
                lastPayload.assign(body.begin() + q + 2, body.end());
                const size_t s = lastPayload.find("\"s\":");
                const std::string seq = lastPayload.substr(s + 4, lastPayload.find(',', s) - s - 4);
                if (topic != "teloro/v1/" + user + "/telemetry") break;
                switch (reply) {
                    case Reply::Ok: publishAck("{\"ack\":" + seq + ",\"wm\":0}"); break;
                    case Reply::Retry: publishAck("{\"ack\":" + seq + ",\"wm\":0,\"err\":\"retry\"}"); break;
                    case Reply::Rejected: publishAck("{\"ack\":" + seq + ",\"wm\":0,\"err\":\"rejected\"}"); break;
                    case Reply::StaleThenOk:
                        publishAck("{\"ack\":1,\"dup\":true,\"wm\":0}");
                        publishAck("{\"ack\":" + seq + ",\"dup\":true,\"wm\":0}");
                        break;
                    case Reply::Silent: break;
                }
                break;
            }
        }
        return true;
    }
};

int main() {
    uint8_t enc[4];
    CHECK(mqttEncodeLength(0, enc) == 1 && enc[0] == 0);
    CHECK(mqttEncodeLength(127, enc) == 1 && enc[0] == 127);
    CHECK(mqttEncodeLength(128, enc) == 2 && enc[0] == 0x80 && enc[1] == 1);
    CHECK(mqttEncodeLength(16384, enc) == 3);

    FakeClock clock;
    FakeBroker b;
    MqttConfig cfg{"broker", 1883, false, "dev-7", "tok-abc"};
    MqttUplink up(b, clock, cfg);
    std::string batch = "{\"d\":\"dev-7\",\"s\":5,\"m\":[{\"n\":\"flow\",\"v\":1.5,\"t\":\"2026-11-28T10:00:00Z\"}]}";
    // Long enough to need a two-byte remaining length.
    std::string big = "{\"d\":\"dev-7\",\"s\":6,\"m\":[" + std::string(300, ' ') + "]}";
    Ack ack;

    CHECK(up.send(batch.data(), batch.size(), ack) == SendResult::Ok);
    CHECK(ack.seq == 5 && !ack.duplicate);
    CHECK(b.clientId == "dev-7" && b.user == "dev-7" && b.pass == "tok-abc");
    CHECK(b.lastPayload == batch);
    CHECK(up.send(big.data(), big.size(), ack) == SendResult::Ok && ack.seq == 6);
    CHECK(b.connects == 1);  // one session for many batches

    // A stale ack for an older retry is skipped; the matching one counts.
    b.reply = FakeBroker::Reply::StaleThenOk;
    CHECK(up.send(batch.data(), batch.size(), ack) == SendResult::Ok && ack.seq == 5 && ack.duplicate);

    // Database down on the cloud side: retry, session stays up.
    b.reply = FakeBroker::Reply::Retry;
    CHECK(up.send(batch.data(), batch.size(), ack) == SendResult::Retry);
    CHECK(up.connected());
    b.reply = FakeBroker::Reply::Rejected;
    CHECK(up.send(batch.data(), batch.size(), ack) == SendResult::Rejected);

    // No ack at all (PUBACK only): not delivered, reconnect next time.
    b.reply = FakeBroker::Reply::Silent;
    CHECK(up.send(batch.data(), batch.size(), ack) == SendResult::Retry);
    CHECK(!up.connected());
    b.reply = FakeBroker::Reply::Ok;
    CHECK(up.send(batch.data(), batch.size(), ack) == SendResult::Ok);
    CHECK(b.connects == 2);

    // Idle session: ping before publishing.
    clock.advance(45000);
    CHECK(up.send(batch.data(), batch.size(), ack) == SendResult::Ok);
    CHECK(b.pings == 1 && b.connects == 2);

    // Server closed the socket while idle: ping fails, reconnect, deliver.
    clock.advance(45000);
    b.open = false;
    CHECK(up.send(batch.data(), batch.size(), ack) == SendResult::Ok);
    CHECK(b.connects == 3);

    // Expired or revoked activation token.
    up.disconnect();
    b.connackCode = 5;
    CHECK(up.send(batch.data(), batch.size(), ack) == SendResult::Unauthorized);
    CHECK(up.lastConnack() == 5);

    // Network down.
    b.connackCode = 0;
    b.refuseConnect = true;
    CHECK(up.send(batch.data(), batch.size(), ack) == SendResult::Retry);

    // Not a batch.
    CHECK(up.send("{}", 2, ack) == SendResult::Rejected);
    TEST_MAIN_END("mqtt");
}
