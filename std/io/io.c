/* std/io: length-aware output (fd 1 = stdout, fd 2 = stderr) and byte-at-a-time stdin. */

#include "runtime.h"

static FILE* aster_io_stream(int32_t fd) {
    return fd == 2 ? stderr : stdout;
}

/* Writes `s` (and an optional trailing newline) with a single fwrite call so that a line
   printed from one thread is never interleaved with output from another thread. */
void aster_io_write(int32_t fd, AsterStr s, bool nl) {
    FILE* f = aster_io_stream(fd);
    if (!nl) {
        if (s.len > 0) {
            fwrite(s.ptr, 1, s.len, f);
        }
        return;
    }
    char stackbuf[512];
    char* buf = (s.len + 1 <= sizeof(stackbuf)) ? stackbuf : (char*)aster_alloc(s.len + 1);
    if (s.len > 0) {
        memcpy(buf, s.ptr, s.len);
    }
    buf[s.len] = '\n';
    fwrite(buf, 1, s.len + 1, f);
    if (buf != stackbuf) {
        free(buf);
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
