/* std/thread: OS threads on top of pthread. */

#include "runtime.h"

typedef struct {
    pthread_t tid;
    AsterOwnedClosure fn_once;
    void* result_slot;
    const AsterTypeInfo* result_ti;
    atomic_int refs; /* the running thread and its handle: the last to let go frees this */
    bool joined;     /* only the handle's owner reads and writes it */
    bool taken;      /* set to true by join() after pthread_join */
} AsterThread;

static void aster_thread_unref(AsterThread* t) {
    if (atomic_fetch_sub_explicit(&t->refs, 1, memory_order_acq_rel) == 1) {
        if (!t->taken && t->result_slot && t->result_ti) {
            aster_drop_any(t->result_ti, t->result_slot);
        }
        free(t->result_slot);
        free(t);
    }
}

static void* aster_thread_entry(void* raw) {
    AsterThread* t = (AsterThread*)raw;
    ((void (*)(void*, void*))t->fn_once.fn)(t->fn_once.env, t->result_slot);
    aster_thread_unref(t);
    return NULL;
}

void* aster_thread_spawn_any(void* f_ptr, void* slot, void* ti) {
    AsterThread* t = (AsterThread*)aster_alloc(sizeof(AsterThread));
    memcpy(&t->fn_once, f_ptr, sizeof(AsterOwnedClosure));
    t->result_slot = slot;
    t->result_ti = aster_type_keep((const AsterTypeInfo*)ti); /* the thread may outlive the caller */
    t->joined = false;
    t->taken = false;
    atomic_init(&t->refs, 2);
    if (pthread_create(&t->tid, NULL, aster_thread_entry, t) != 0) {
        aster_panic("pthread_create failed", __FILE__, __LINE__);
    }
    return (void*)t;
}

void aster_thread_join_any(void* raw) {
    AsterThread* t = (AsterThread*)raw;
    if (pthread_join(t->tid, NULL) != 0) {
        aster_panic("pthread_join failed", __FILE__, __LINE__);
    }
    t->joined = true;
    t->taken = true;
}

/* A JoinHandle goes: a thread nobody joined is detached, so the system reclaims it when it ends. */
void aster_thread_release(void* raw) {
    AsterThread* t = (AsterThread*)raw;
    if (!t->joined) {
        pthread_detach(t->tid);
    }
    aster_thread_unref(t);
}
