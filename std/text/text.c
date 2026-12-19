/* std/text: floating-point text parsing helper. */

#include "runtime.h"

/* Parses a decimal floating-point number without leading/trailing whitespace. Returns true on success. */
bool aster_parse_f64(AsterStr s, double* out) {
    /* Reject whitespace, hex floats (0x...) and nan/inf spellings, which strtod takes: require a digit or dot after an
       optional sign. */
    const char* p = s.ptr;
    if (*p == '+' || *p == '-') {
        p++;
    }
    bool starts_number = (*p >= '0' && *p <= '9') || *p == '.';
    bool hex = p[0] == '0' && (p[1] == 'x' || p[1] == 'X');
    if (!starts_number || hex) {
        return false;
    }
    char* end = NULL;
    double v = strtod(s.ptr, &end);
    if (end != s.ptr + s.len || v - v != 0) { /* something after the number, or an infinity */
        return false;
    }
    *out = v;
    return true;
}
