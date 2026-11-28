#pragma once
#include <cstdio>

inline int& failures() {
    static int f = 0;
    return f;
}

#define CHECK(cond)                                                     \
    do {                                                                \
        if (!(cond)) {                                                  \
            std::printf("FAIL %s:%d: %s\n", __FILE__, __LINE__, #cond); \
            ++failures();                                               \
        }                                                               \
    } while (0)

#define TEST_MAIN_END(name)                                         \
    if (failures() == 0) std::printf(name ": all tests passed\n"); \
    return failures() == 0 ? 0 : 1
