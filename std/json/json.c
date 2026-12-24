/* std/json: finding what JSON has to escape. */

#include "runtime.h"

#include <string.h>

/* The place of the first byte of s, from `from` on, that a JSON string cannot hold as it is: a control character, a quote or
   a backslash. The length of s if there is none. Looks at eight bytes at a time. */
size_t aster_json_plain(AsterStr s, size_t from) {
    const char* p = aster_str_ptr(&s);
    size_t n = aster_str_len(&s), i = from;
    const uint64_t ones = UINT64_C(0x0101010101010101), tops = ones << 7;
    for (; n - i >= 8; i += 8) {
        uint64_t w;
        memcpy(&w, p + i, 8);
        /* x - ones has the top bit of a byte set where x had a zero byte, and ~x leaves out those that had it before. A
           borrow can only mark a byte after one that is really there, so the loop never goes past one, nor stops early. */
        uint64_t quote = w ^ (ones * '"'), slash = w ^ (ones * '\\');
        if ((((w - ones * 32) & ~w) | ((quote - ones) & ~quote) | ((slash - ones) & ~slash)) & tops) {
            break;
        }
    }
    for (; i < n; i++) {
        uint8_t c = (uint8_t)p[i];
        if (c < 32 || c == '"' || c == '\\') {
            break;
        }
    }
    return i;
}
