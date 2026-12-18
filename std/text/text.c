/* std/text: floating-point text parsing helper. */

#include "runtime.h"

/* Parses a decimal floating-point number without leading/trailing whitespace. Returns true on success. */
bool aster_parse_f64(AsterStr s, double* out) {
    if (s.len == 0 || memchr(s.ptr, '\0', s.len) != NULL) {
        return false;
    }
    unsigned char first = (unsigned char)s.ptr[0];
    if (first == ' ' || first == '\t' || first == '\n' || first == '\r' || first == '\v' || first == '\f') {
        return false;
    }
    /* Reject hex floats (0x...) and nan/inf spellings; require a digit or leading sign + digit/dot. */
    size_t i = (first == '+' || first == '-') ? 1 : 0;
    if (i >= s.len) {
        return false;
    }
    unsigned char c = (unsigned char)s.ptr[i];
    if (!((c >= '0' && c <= '9') || c == '.')) {
        return false;
    }
    if (c == '0' && i + 1 < s.len && (s.ptr[i + 1] == 'x' || s.ptr[i + 1] == 'X')) {
        return false;
    }
    char stack_buf[128];
    char* heap = NULL;
    char* buf = stack_buf;
    if (s.len >= sizeof stack_buf) {
        heap = (char*)aster_alloc(s.len + 1);
        buf = heap;
    }
    memcpy(buf, s.ptr, s.len);
    buf[s.len] = '\0';
    char* end = NULL;
    double v = strtod(buf, &end);
    bool ok = (end == buf + s.len) && (v == v) && (v != (1.0 / 0.0)) && (v != -(1.0 / 0.0));
    free(heap);
    if (ok) {
        *out = v;
    }
    return ok;
}
