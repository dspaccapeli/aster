/* std/sync: shared blocks behind Mutex<T>, Shared<T>, and Atomic handles. */

#include "sync_internal.h"

void aster_handle_retain(void* raw) {
    atomic_fetch_add_explicit(&((AsterHandleBlock*)raw)->handles, 1, memory_order_relaxed);
}

/* True when the last handle is gone: the caller frees what the block holds, then the block. acq_rel rather than a
   release plus an acquire fence on the last one: the same guarantee, and ThreadSanitizer does not model fences. */
bool aster_handle_release(void* raw) {
    return atomic_fetch_sub_explicit(&((AsterHandleBlock*)raw)->handles, 1, memory_order_acq_rel) == 1;
}

void* aster_shared_new(void) {
    return aster_handle_new(sizeof(AsterHandleBlock));
}

void aster_shared_free(void* raw) {
    free(raw);
}

/* A Mutex hands the lock straight to the longest waiter, so a task waiting for it parks instead of holding its worker
   on a pthread mutex. guard protects the fields, and is never held while the value's closure runs. */
typedef struct {
    atomic_size_t handles;
    pthread_mutex_t guard;
    bool locked;
    uintptr_t owner; /* aster_exec_id() of the holder */
    AsterParker* head;
    AsterParker* tail;
} AsterMutexBlock;

void* aster_mutex_new(void) {
    AsterMutexBlock* m = (AsterMutexBlock*)aster_handle_new(sizeof(AsterMutexBlock));
    pthread_mutex_init(&m->guard, NULL);
    return m;
}

void aster_mutex_lock(void* raw) {
    AsterMutexBlock* m = (AsterMutexBlock*)raw;
    uintptr_t me = aster_exec_id();
    pthread_mutex_lock(&m->guard);
    if (!m->locked) {
        m->locked = true;
        m->owner = me;
        pthread_mutex_unlock(&m->guard);
        return;
    }
    if (m->owner == me) {
        pthread_mutex_unlock(&m->guard);
        aster_panic("Mutex locked again by the thread that holds it, inside its own lock call", __FILE__, __LINE__);
    }
    AsterParker p;
    aster_parker_init(&p);
    if (m->tail) {
        m->tail->next = &p;
    } else {
        m->head = &p;
    }
    m->tail = &p;
    aster_park(&p, &m->guard, -1); /* woken as the new owner */
    pthread_mutex_lock(&m->guard);   /* the unlocker woke p holding guard: once we have it, it is done with p */
    pthread_mutex_unlock(&m->guard);
    aster_parker_destroy(&p);
}

void aster_mutex_unlock(void* raw) {
    AsterMutexBlock* m = (AsterMutexBlock*)raw;
    pthread_mutex_lock(&m->guard);
    AsterParker* next = m->head;
    if (next) {
        m->head = next->next;
        if (!m->head) {
            m->tail = NULL;
        }
        m->owner = next->id;
        aster_unpark(next);
    } else {
        m->locked = false;
        m->owner = 0;
    }
    pthread_mutex_unlock(&m->guard);
}

void aster_mutex_free(void* raw) {
    AsterMutexBlock* m = (AsterMutexBlock*)raw;
    pthread_mutex_destroy(&m->guard);
    free(m);
}

typedef struct {
    atomic_size_t handles;
    _Atomic(int64_t) value;
} AsterAtomicBlock;

void* aster_atomic_new(int64_t init) {
    AsterAtomicBlock* a = (AsterAtomicBlock*)aster_handle_new(sizeof(AsterAtomicBlock));
    atomic_init(&a->value, init);
    return a;
}

int64_t aster_atomic_load(void* raw) {
    return atomic_load(&((AsterAtomicBlock*)raw)->value);
}

void aster_atomic_store(void* raw, int64_t v) {
    atomic_store(&((AsterAtomicBlock*)raw)->value, v);
}

/* Returns the new value, as Go's atomic Add does. */
int64_t aster_atomic_add(void* raw, int64_t delta) {
    int64_t old = atomic_fetch_add(&((AsterAtomicBlock*)raw)->value, delta);
    return (int64_t)((uint64_t)old + (uint64_t)delta);
}

bool aster_atomic_compare_exchange(void* raw, int64_t expected, int64_t desired) {
    return atomic_compare_exchange_strong(&((AsterAtomicBlock*)raw)->value, &expected, desired);
}

void aster_atomic_free(void* raw) {
    free(raw);
}
