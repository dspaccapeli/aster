/* std/io: length-aware output (fd 1 = stdout, fd 2 = stderr) and byte-at-a-time stdin. */

#include "runtime.h"

/* A single fwrite call, so that a line printed from one thread is never interleaved with output from another thread. */
void aster_io_write(int32_t fd, AsterStr s) {
    if (aster_str_len(&s) > 0) {
        fwrite(aster_str_ptr(&s), 1, aster_str_len(&s), fd == 2 ? stderr : stdout);
    }
}

void aster_io_flush(void) {
    fflush(stdout);
    fflush(stderr);
}

/* The next byte of standard input, or -1 at its end. */
int32_t aster_io_read_byte(void) {
    int c = getchar();
    return c == EOF ? -1 : (int32_t)c;
}
