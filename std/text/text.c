/* std/text: floating-point text parsing helper. */

#include "runtime.h"

#include <math.h>

/* Parses a decimal floating-point number without leading/trailing whitespace. Returns true on success. */
bool aster_parse_f64(AsterStr s, double* out) {
    const char* text = aster_str_ptr(&s);
    if (aster_str_len(&s) == 0) {
        return false;
    }
    /* Reject whitespace, hex floats (0x...) and nan/inf spellings, which strtod takes: require a digit or dot after an
       optional sign. */
    const char* p = text;
    if (*p == '+' || *p == '-') {
        p++;
    }
    bool starts_number = (*p >= '0' && *p <= '9') || *p == '.';
    bool hex = p[0] == '0' && (p[1] == 'x' || p[1] == 'X');
    if (!starts_number || hex) {
        return false;
    }
    char* end = NULL;
    double v = strtod(text, &end);
    if (end != text + aster_str_len(&s) || !isfinite(v)) {
        return false;
    }
    *out = v;
    return true;
}
