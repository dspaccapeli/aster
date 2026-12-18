/* Internal handle refcounting shared between std/sync/sync.c and std/sync/chan.c. */

#ifndef ASTER_SYNC_INTERNAL_H
#define ASTER_SYNC_INTERNAL_H

#include "runtime.h"

typedef struct {
    atomic_size_t handles;
} AsterHandleBlock;

static inline void* aster_handle_new(size_t size) {
    AsterHandleBlock* b = (AsterHandleBlock*)aster_alloc(size);
    memset(b, 0, size);
    atomic_init(&b->handles, 1);
    return b;
}

void aster_handle_retain(void* raw);
bool aster_handle_release(void* raw);

#endif // ASTER_SYNC_INTERNAL_H
