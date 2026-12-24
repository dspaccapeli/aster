/* std/core: the order of str, and what Builder does with its text. */

#include "runtime.h"

#include <stddef.h>

/* -1, 0 or 1: the order of the first bytes that differ, or else of the lengths. */
int32_t aster_str_cmp(AsterStr a, AsterStr b) {
    size_t a_len = aster_str_len(&a), b_len = aster_str_len(&b), n = a_len < b_len ? a_len : b_len;
    if (n > 0) {
        /* Most texts that are sorted differ early: the first byte then saves the call. */
        const char *pa = aster_str_ptr(&a), *pb = aster_str_ptr(&b);
        int c = (int)(uint8_t)pa[0] - (int)(uint8_t)pb[0];
        if (c == 0) {
            c = memcmp(pa, pb, n);
        }
        if (c != 0) {
            return c < 0 ? -1 : 1;
        }
    }
    return (a_len > b_len) - (a_len < b_len);
}

/* A Builder is a str that grows and the capacity of its block, if it has one: the bytes there, with the zero byte after
   the text. No other str counts in that block until aster_builder_into_str gives the text away. These functions take the
   two apart so that text can be short enough for the str itself at any time. */

static void builder_set_len(AsterStr* text, size_t len) {
    if (aster_str_is_long(text)) {
        text->_block->bytes[len] = 0;
        text->_len = len | ASTER_STR_LONG;
    } else {
        text->_len = len; /* the bytes after it are zeros already */
    }
}

/* Moves the text to a block with room for extra more bytes, and often for more, so that adding to it many times is cheap.
   Kept out of the functions that add to the text, which would otherwise save the registers it needs each time. */
__attribute__((noinline, cold)) static void builder_grow(AsterStr* text, size_t* cap, size_t extra) {
    size_t len = aster_str_len(text), room = *cap * 2;
    if (extra > PTRDIFF_MAX / 2 - sizeof(AsterTextBlock) - len) {
        aster_panic("Builder is too large", __FILE__, __LINE__);
    }
    size_t need = len + extra + 1;
    if (room < need) {
        room = need;
    }
    if (room < 32) {
        room = 32;
    }
    bool had_block = aster_str_is_long(text);
    AsterTextBlock* b = (AsterTextBlock*)aster_realloc(had_block ? text->_block : NULL, sizeof(AsterTextBlock) + room);
    if (!had_block) {
        memcpy(b->bytes, text->_text, ASTER_STR_SHORT + 1);
    }
    atomic_init(&b->count, 1);
    text->_ptr = b->bytes;
    text->_block = b;
    text->_len = len | ASTER_STR_LONG;
    *cap = room;
}

/* Makes room for extra more bytes, and returns where they go. */
static inline char* builder_room(AsterStr* text, size_t* cap, size_t extra) {
    size_t len = aster_str_len(text);
    if (!aster_str_is_long(text)) {
        if (extra <= ASTER_STR_SHORT - len) {
            return text->_text + len;
        }
    } else if (extra < *cap - len) {
        return text->_block->bytes + len;
    }
    builder_grow(text, cap, extra);
    return text->_block->bytes + len;
}

void aster_builder_reserve(AsterStr* text, size_t* cap, size_t extra) {
    builder_room(text, cap, extra);
}

/* Copies n bytes. Most of what is added to a Builder is a few bytes long, for which calling memcpy costs more than the
   copy: those are their first and their last bytes, which may overlap. */
static inline void builder_copy(char* to, const char* from, size_t n) {
    if (n > 16) {
        memcpy(to, from, n);
    } else if (n >= 8) {
        uint64_t a, b;
        memcpy(&a, from, 8);
        memcpy(&b, from + n - 8, 8);
        memcpy(to, &a, 8);
        memcpy(to + n - 8, &b, 8);
    } else if (n >= 4) {
        uint32_t a, b;
        memcpy(&a, from, 4);
        memcpy(&b, from + n - 4, 4);
        memcpy(to, &a, 4);
        memcpy(to + n - 4, &b, 4);
    } else if (n > 0) {
        char a = from[0], b = from[n / 2], c = from[n - 1];
        to[0] = a;
        to[n / 2] = b;
        to[n - 1] = c;
    }
}

void aster_builder_push(AsterStr* text, size_t* cap, AsterStr s) {
    size_t n = aster_str_len(&s);
    char* to = builder_room(text, cap, n);
    builder_set_len(text, aster_str_len(text) + n);
    builder_copy(to, aster_str_ptr(&s), n);
}

void aster_builder_push_byte(AsterStr* text, size_t* cap, uint8_t b) {
    *builder_room(text, cap, 1) = (char)b;
    builder_set_len(text, aster_str_len(text) + 1);
}

/* Appends n, or the negative number whose bits n holds if neg. */
void aster_builder_push_int(AsterStr* text, size_t* cap, uint64_t n, bool neg) {
    char tmp[24];
    size_t at = sizeof tmp;
    if (neg) {
        n = 0 - n;
    }
    do {
        tmp[--at] = (char)('0' + (n % 10));
        n /= 10;
    } while (n > 0);
    if (neg) {
        tmp[--at] = '-';
    }
    size_t len = sizeof tmp - at;
    char* to = builder_room(text, cap, len);
    builder_copy(to, tmp + at, len);
    builder_set_len(text, aster_str_len(text) + len);
}

void aster_builder_push_float(AsterStr* text, size_t* cap, double v, bool single) {
    char tmp[ASTER_FLOAT_BUF];
    aster_format_float(tmp, v, single);
    aster_builder_push(text, cap, aster_str_lit(tmp, strlen(tmp)));
}

void aster_builder_clear(AsterStr* text) {
    if (aster_str_is_long(text)) {
        builder_set_len(text, 0); /* and keeps the block */
    } else {
        *text = aster_str_lit("", 0);
    }
}

/* The text of a Builder that ends, as a str: with the Builder's block, unless it is short enough for the str itself. */
AsterStr aster_builder_into_str(AsterStr* text) {
    AsterStr s = *text;
    *text = aster_str_lit("", 0);
    return aster_str_is_long(&s) ? aster_str_from_block(s._block, aster_str_len(&s)) : s;
}

/* A copy of the text of a Builder that goes on. */
AsterStr aster_builder_to_str(AsterStr text) {
    return aster_str_from_bytes((const uint8_t*)aster_str_ptr(&text), aster_str_len(&text));
}
