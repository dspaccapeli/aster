/* std/core: Builder copy and float-to-text helpers. */

#include "runtime.h"

void aster_str_copy(uint8_t* dst, AsterStr s) {
    if (s.len > 0) {
        memcpy(dst, s.ptr, s.len);
    }
}

/* Writes a number to dst, which has room for ASTER_FLOAT_BUF bytes, and returns its length. */
size_t aster_float_to_text(uint8_t* dst, double v, bool single) {
    aster_format_float((char*)dst, v, single);
    return strlen((char*)dst);
}
