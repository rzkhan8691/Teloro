cmake_minimum_required(VERSION 3.16)
project(teloro_sdk CXX)
set(CMAKE_CXX_STANDARD 17)
set(CMAKE_CXX_STANDARD_REQUIRED ON)
add_compile_options(-Wall -Wextra -Werror)

add_library(teloro_sdk src/outbox.cpp)
target_include_directories(teloro_sdk PUBLIC include)

enable_testing()
add_executable(outbox_test test/outbox_test.cpp)
target_link_libraries(outbox_test teloro_sdk)
add_test(NAME outbox_test COMMAND outbox_test)
