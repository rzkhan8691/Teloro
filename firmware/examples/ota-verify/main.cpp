// Host tool: runs an image through the device's OTA verification path.
// Used by CI to prove backend signing (teloro-fwsign) and firmware
// verification agree.
//   ota-verify <fw.pub.hex> <manifest.json> <image.bin> <workdir>
#include <cstdio>
#include <fstream>
#include <iterator>
#include <string>
#include <vector>

#include "posix_port.h"
#include "teloro/ota.h"

int main(int argc, char** argv) {
    if (argc != 5) {
        std::fprintf(stderr, "usage: ota-verify <fw.pub.hex> <manifest.json> <image.bin> <workdir>\n");
        return 2;
    }
    std::ifstream kf(argv[1]);
    std::string hex;
    kf >> hex;
    if (hex.size() != 130) return std::fprintf(stderr, "bad public key\n"), 1;
    uint8_t key[65];
    for (int i = 0; i < 65; ++i) key[i] = static_cast<uint8_t>(std::stoi(hex.substr(2 * i, 2), nullptr, 16));
    std::ifstream mf(argv[2]);
    std::string json((std::istreambuf_iterator<char>(mf)), {});
    std::ifstream imf(argv[3], std::ios::binary);
    std::vector<uint8_t> img((std::istreambuf_iterator<char>(imf)), {});

    teloro::Manifest m;
    if (!teloro::parseManifest(json.c_str(), json.size(), m)) return std::fprintf(stderr, "bad manifest\n"), 1;
    const std::string dir = argv[4];
    teloro::posix::FileOtaFlash flash(dir + "/slot.bin", 4 * 1024 * 1024);
    teloro::posix::FileBootControl boot(dir + "/boot.state");
    teloro::posix::OpenSslSha256 sha;
    teloro::posix::OpenSslVerifier ver;
    teloro::OtaUpdater ota(flash, boot, sha, ver, key, "0.0.0");
    teloro::OtaError e = ota.begin(m);
    for (size_t off = 0; e == teloro::OtaError::None && off < img.size(); off += 4096)
        e = ota.write(img.data() + off, std::min<size_t>(4096, img.size() - off));
    if (e == teloro::OtaError::None) e = ota.finish();
    std::printf("ota-verify: %s (error code %d)\n", e == teloro::OtaError::None ? "ACCEPTED" : "REJECTED",
                static_cast<int>(e));
    return e == teloro::OtaError::None ? 0 : 1;
}
