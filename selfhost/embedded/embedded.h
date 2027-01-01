/* The files that the program carries. gen_embedded writes files.c, which defines them. */
#ifndef SELFHOST_EMBEDDED_H
#define SELFHOST_EMBEDDED_H

#include <stddef.h>

typedef struct {
    const unsigned char* path;
    size_t path_len;
    const unsigned char* data;
    size_t data_len;
} EmbeddedFile;

extern const EmbeddedFile embedded_files[];
extern const size_t embedded_file_count;

#endif
