/* std/core: the order of str, Builder allocation, zero-copy into_str, and number-to-text helpers. */

#include "runtime.h"

#include <stddef.h>

/* -1, 0 or 1: the order of the first bytes that differ, or else of the lengths. An empty str may have no pointer. */
int32_t aster_str_cmp(AsterStr a, AsterStr b) {
    size_t n = a.len < b.len ? a.len : b.len;
    if (n > 0) {
        /* Most texts that are sorted differ early: the first byte then saves the call. */
        int c = (int)(uint8_t)a.ptr[0] - (int)(uint8_t)b.ptr[0];
        if (c == 0) {
            c = memcmp(a.ptr, b.ptr, n);
        }
        if (c != 0) {
            return c < 0 ? -1 : 1;
        }
    }
    return (a.len > b.len) - (a.len < b.len);
}

void aster_str_copy(uint8_t* dst, AsterStr s) {
    if (s.len > 0) {
        memcpy(dst, s.ptr, s.len);
    }
}

/* Allocates or grows an AsterTextBlock with room for `cap` bytes (including trailing NUL),
   returning a pointer to `b->bytes`. `ptr` may be NULL. */
uint8_t* aster_builder_realloc(uint8_t* ptr, size_t cap) {
    if (cap > SIZE_MAX - sizeof(AsterTextBlock)) {
        aster_panic("Builder is too large", __FILE__, __LINE__);
    }
    AsterTextBlock* old_b = ptr ? (AsterTextBlock*)(ptr - offsetof(AsterTextBlock, bytes)) : NULL;
    AsterTextBlock* b = (AsterTextBlock*)aster_realloc(old_b, sizeof(AsterTextBlock) + cap);
    return (uint8_t*)b->bytes;
}

void aster_builder_free(uint8_t* ptr) {
    if (ptr) {
        free(ptr - offsetof(AsterTextBlock, bytes));
    }
}

/* Transfers ownership of a Builder's AsterTextBlock-backed buffer into a counted AsterStr. */
AsterStr aster_builder_into_str(uint8_t* ptr, size_t len) {
    if (len == 0 || !ptr) {
        aster_builder_free(ptr);
        return aster_str_lit("", 0);
    }
    AsterTextBlock* b = (AsterTextBlock*)(ptr - offsetof(AsterTextBlock, bytes));
    atomic_init(&b->count, 1);
    b->bytes[len] = 0;
    AsterStr s;
    s.ptr = b->bytes;
    s.len = len;
    s.block = b;
    return s;
}

static void builder_reserve_exact(uint8_t** ptr_io, size_t count, size_t* cap_io, size_t extra) {
    size_t need = count + extra + 1;
    if (need <= extra) {
        aster_panic("Builder is too large", __FILE__, __LINE__);
    }
    if (need <= *cap_io) {
        return;
    }
    size_t cap = *cap_io * 2;
    if (cap < need) {
        cap = need;
    }
    if (cap < 16) {
        cap = 16;
    }
    *ptr_io = aster_builder_realloc(*ptr_io, cap);
    *cap_io = cap;
}

/* Appends n, or the negative number whose bits n holds if neg. Formats into a stack buffer first so Builder only
   reserves the exact digit count (avoiding realloc). */
void aster_builder_push_int(uint8_t** ptr_io, size_t* count_io, size_t* cap_io, uint64_t n, bool neg) {
    char tmp[24];
    size_t len = 0;
    if (neg) {
        n = 0 - n;
    }
    do {
        tmp[len++] = (char)('0' + (n % 10));
        n /= 10;
    } while (n > 0);
    if (neg) {
        tmp[len++] = '-';
    }
    size_t count = *count_io;
    builder_reserve_exact(ptr_io, count, cap_io, len);
    uint8_t* dst = *ptr_io + count;
    for (size_t j = 0; j < len; j++) {
        dst[j] = (uint8_t)tmp[len - 1 - j];
    }
    dst[len] = 0;
    *count_io = count + len;
}

/* Writes a number to dst, which has room for ASTER_FLOAT_BUF bytes, and returns its length. */
size_t aster_float_to_text(uint8_t* dst, double v, bool single) {
    aster_format_float((char*)dst, v, single);
    return strlen((char*)dst);
}
