#ifndef ASTER_RUNTIME_H
#define ASTER_RUNTIME_H

#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

typedef struct {
    const char* ptr;
    size_t len;
} AsterStr;

static inline AsterStr aster_str_lit(const char* ptr, size_t len) {
    AsterStr s;
    s.ptr = ptr;
    s.len = len;
    return s;
}

static inline void aster_panic(const char* msg, const char* file, int line) {
    fprintf(stderr, "panic at %s:%d: %s\n", file, line, msg);
    abort();
}

static inline void aster_bounds_check(size_t idx, size_t len, const char* file, int line) {
    if (idx >= len) {
        fprintf(stderr, "panic at %s:%d: index %zu out of bounds (len %zu)\n", file, line, idx, len);
        abort();
    }
}

typedef struct {
    size_t size;
    size_t align;
    void (*drop)(void* self);
} AsterTypeInfo;

static inline void aster_drop_any(const AsterTypeInfo* ti, void* ptr) {
    if (ti && ti->drop) {
        ti->drop(ptr);
    }
}

#endif // ASTER_RUNTIME_H
