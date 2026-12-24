/* std/test: the record of a property's choices (property.aster), which has to outlive the test: a failure ends the process.
   `aster test` names a file for it in ASTER_TEST_RECORD, and memory shared with that file is there however the test ends. */

#include "runtime.h"

#include <fcntl.h>
#include <sys/mman.h>
#include <unistd.h>

static atomic_bool busy;
static uint64_t* record;

/* The record, or NULL if a test.check is running already. Without a file, nobody will read it. */
uint64_t* aster_test_enter(size_t words) {
    if (atomic_exchange(&busy, true)) {
        return NULL;
    }
    const char* path = getenv("ASTER_TEST_RECORD");
    if (!record && path) {
        int fd = open(path, O_RDWR | O_CREAT, 0600);
        void* p = MAP_FAILED;
        if (fd >= 0 && ftruncate(fd, (off_t)(words * 8)) == 0) {
            p = mmap(NULL, words * 8, PROT_READ | PROT_WRITE, MAP_SHARED, fd, 0);
        }
        if (p == MAP_FAILED) {
            aster_panic("test.check cannot open its record", __FILE__, __LINE__);
        }
        close(fd);
        record = p;
    }
    if (!record) {
        record = aster_alloc(words * 8);
        memset(record, 0, words * 8);
    }
    return record;
}

void aster_test_leave(void) {
    atomic_store(&busy, false);
}

/* Ends a test that `aster test` ran again only to try other values. */
void aster_test_done(void) {
    fflush(stdout);
    _exit(0);
}
