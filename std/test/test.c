/* std/test: the record of a property's choices (property.aster), which has to outlive the test: a failure ends the process.
   `aster test` names a file for it in ASTER_TEST_RECORD, and memory shared with that file is there however the test ends. */

#include "runtime.h"

#include <fcntl.h>
#include <sys/mman.h>
#include <sys/uio.h>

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

/* Adds to the file that ASTER_TEST_REPORT names: the kind and the lengths of a and b on a line, then a and b. It is one write, so
   that threads do not mix theirs. internal/driver/property.go reads it. */
void aster_test_report(AsterStr kind, AsterStr a, AsterStr b) {
    const char* path = getenv("ASTER_TEST_REPORT");
    if (!path || !*path) return;
    int fd = open(path, O_WRONLY | O_CREAT | O_APPEND, 0600);
    if (fd < 0) return;
    char head[64];
    int n = snprintf(head, sizeof head, "%s %zu %zu\n", aster_str_ptr(&kind), aster_str_len(&a), aster_str_len(&b));
    struct iovec parts[] = {
        { head, (size_t)n },
        { (void*)(uintptr_t)aster_str_ptr(&a), aster_str_len(&a) },
        { (void*)(uintptr_t)aster_str_ptr(&b), aster_str_len(&b) },
    };
    ssize_t written = writev(fd, parts, 3);
    (void)written; /* the text for people has it too */
    close(fd);
}
