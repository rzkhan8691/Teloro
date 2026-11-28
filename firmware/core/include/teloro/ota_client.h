// Teloro firmware SDK: OTA client. Talks to the cloud's OTA endpoints and
// feeds the image into OtaUpdater.
//
//   GET  /v1/ota/check            -> 204 nothing to do, 200 manifest + "url"
//   GET  <url>                    -> image bytes (streamed into the spare slot)
//   POST /v1/ota/report           -> {"version":..,"status":..}
#pragma once

#include "teloro/hal.h"
#include "teloro/ota.h"
#include "teloro/uplink.h"

namespace teloro {

enum class OtaCheck : uint8_t {
    NoUpdate,   // nothing offered
    Activated,  // image verified and set to boot next: reboot when convenient
    Rejected,   // offered image failed verification (reported as "failed")
    NetError,   // try again later
};

class OtaClient {
public:
    OtaClient(Socket& sock, const HttpConfig& cfg, OtaUpdater& updater)
        : sock_(sock), cfg_(cfg), updater_(updater) {}

    OtaCheck checkAndApply();
    // status: downloading | installed | failed | rolled_back
    bool report(const char* version, const char* status);
    const Manifest& offered() const { return manifest_; }

private:
    // Sends a request; returns HTTP status or -1. If sink is set, the body
    // is streamed to it; otherwise up to cap bytes are copied into body.
    int request(const char* method, const char* path, const char* body, size_t bodyLen, char* out, size_t cap,
                size_t* outLen, bool (*sink)(void*, const uint8_t*, size_t), void* sinkCtx);

    Socket& sock_;
    HttpConfig cfg_;
    OtaUpdater& updater_;
    Manifest manifest_{};
};

}  // namespace teloro
