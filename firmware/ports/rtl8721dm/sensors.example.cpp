// Example sensor hook: copy to sensors.cpp and adapt per product.
// Called once per second. Readings are buffered even while offline.
#include "teloro/client.h"

extern "C" {
#include "analogin_api.h"
}

void teloro_read_sensors(teloro::Client& client) {
    static analogin_t flowAdc;
    static bool init = false;
    if (!init) {
        analogin_init(&flowAdc, _PB_4);  // 4-20 mA flow transmitter via shunt; pin per board design
        init = true;
    }
    // 0..1 full scale -> 0..100 L/min (calibrate per installation).
    const float frac = analogin_read(&flowAdc);
    client.publish("flow", static_cast<double>(frac) * 100.0);
}
