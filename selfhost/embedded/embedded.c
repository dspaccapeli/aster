#include "embedded.h"
#include "runtime.h"

size_t aster_embedded_count(void);
AsterStr aster_embedded_path(size_t i);
AsterStr aster_embedded_data(size_t i);

size_t aster_embedded_count(void) {
    return embedded_file_count;
}

/* The bytes last as long as the program, so neither of these copies them. */
AsterStr aster_embedded_path(size_t i) {
    return aster_str_lit((const char*)embedded_files[i].path, embedded_files[i].path_len);
}

AsterStr aster_embedded_data(size_t i) {
    return aster_str_lit((const char*)embedded_files[i].data, embedded_files[i].data_len);
}
