/* std/time: monotonic clock, wall clock, and OS thread sleep. */

#include "runtime.h"

#include <errno.h>

uint64_t aster_time_monotonic_ns(void) {
    struct timespec ts;
    if (clock_gettime(CLOCK_MONOTONIC, &ts) != 0 || ts.tv_sec < 0) {
        return 0;
    }
    return (uint64_t)ts.tv_sec * 1000000000ULL + (uint64_t)ts.tv_nsec;
}

void aster_time_realtime(int64_t* secs_out, uint32_t* nanos_out) {
    struct timespec ts;
    if (clock_gettime(CLOCK_REALTIME, &ts) != 0) {
        *secs_out = 0;
        *nanos_out = 0;
        return;
    }
    *secs_out = (int64_t)ts.tv_sec;
    *nanos_out = ts.tv_nsec < 0 ? 0 : (uint32_t)ts.tv_nsec;
}

void aster_time_sleep_ns(uint64_t ns) {
    if (ns == 0) {
        return;
    }
    uint64_t secs = ns / 1000000000ULL;
    uint64_t rem_ns = ns % 1000000000ULL;
    if (secs > (uint64_t)INT64_MAX) {
        secs = (uint64_t)INT64_MAX;
    }
    struct timespec req;
    req.tv_sec = (time_t)secs;
    req.tv_nsec = (long)rem_ns;
    struct timespec rem;
    while (nanosleep(&req, &rem) == -1 && errno == EINTR) {
        req = rem;
    }
}
