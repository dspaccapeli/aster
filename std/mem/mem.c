/* std/mem: raw memory helpers (aster_alloc / aster_realloc / aster_free live in runtime.h). */

#include "runtime.h"

void* aster_mem_alloc_zeroed(size_t size) {
    void* p = calloc(size == 0 ? 1 : size, 1);
    if (!p) {
        aster_panic("out of memory", __FILE__, __LINE__);
    }
    return p;
}

void aster_mem_copy(void* dst, void* src, size_t n) {
    if (n > 0) {
        memmove(dst, src, n);
    }
}

void aster_mem_set(void* dst, uint8_t v, size_t n) {
    if (n > 0) {
        memset(dst, v, n);
    }
}
