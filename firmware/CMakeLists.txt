cmake_minimum_required(VERSION 3.16)
project(teloro_firmware CXX)
set(CMAKE_CXX_STANDARD 17)
set(CMAKE_CXX_STANDARD_REQUIRED ON)
add_compile_options(-Wall -Wextra -Werror)

# Portable SDK core: no heap, no OS, no TLS library.
add_library(teloro_core core/src/outbox.cpp core/src/batch.cpp core/src/uplink.cpp core/src/client.cpp core/src/ota.cpp core/src/ota_client.cpp core/src/mqtt.cpp)
target_include_directories(teloro_core PUBLIC core/include)

# Host port (tests, simulator, CI end-to-end).
find_package(OpenSSL REQUIRED)
add_library(teloro_posix ports/posix/posix_port.cpp)
target_include_directories(teloro_posix PUBLIC ports/posix)
target_link_libraries(teloro_posix PUBLIC teloro_core OpenSSL::Crypto)

add_executable(sensor-node examples/sensor-node/main.cpp)
target_link_libraries(sensor-node teloro_posix)

enable_testing()
foreach(t outbox batch client ota mqtt)
  add_executable(${t}_test core/test/${t}_test.cpp)
  target_link_libraries(${t}_test teloro_posix)
  add_test(NAME ${t}_test COMMAND ${t}_test)
endforeach()

add_executable(ota-verify examples/ota-verify/main.cpp)
target_link_libraries(ota-verify teloro_posix)

add_executable(fleet-sim examples/fleet-sim/main.cpp)
target_link_libraries(fleet-sim teloro_posix)
