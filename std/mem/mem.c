/* std/mem: raw memory helpers (aster_alloc / aster_realloc / aster_free live in runtime.h). */

#include "runtime.h"

void* aster_mem_alloc_zeroed(size_t size) {
    void* p = calloc(size == 0 ? 1 : size, 1);
    if (!p) {
        aster_panic("out of memory", __FILE__, __LINE__);
    }
    return p;
}

/* Grows or shrinks a block from old_size to new_size bytes, zero-filling any new tail. */
void* aster_mem_realloc_zeroed(void* ptr, size_t old_size, size_t new_size) {
    void* p = aster_realloc(ptr, new_size);
    if (new_size > old_size) {
        memset((uint8_t*)p + old_size, 0, new_size - old_size);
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

uint8_t aster_mem_load_u8(void* p, size_t i) {
    return ((const uint8_t*)p)[i];
}

void aster_mem_store_u8(void* p, size_t i, uint8_t v) {
    ((uint8_t*)p)[i] = v;
}
