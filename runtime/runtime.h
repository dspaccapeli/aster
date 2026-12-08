#ifndef ASTER_RUNTIME_H
#define ASTER_RUNTIME_H

#include <pthread.h>
#include <stdatomic.h>
#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

typedef struct {
    const char* ptr;
    size_t len;
} AsterStr;

static inline AsterStr aster_str_lit(const char* ptr, size_t len) {
    AsterStr s;
    s.ptr = ptr;
    s.len = len;
    return s;
}

static inline void aster_panic(const char* msg, const char* file, int line) {
    fprintf(stderr, "panic at %s:%d: %s\n", file, line, msg);
    abort();
}

static inline void aster_bounds_check(size_t idx, size_t len, const char* file, int line) {
    if (idx >= len) {
        fprintf(stderr, "panic at %s:%d: index %zu out of bounds (len %zu)\n", file, line, idx, len);
        abort();
    }
}

static inline void* aster_alloc(size_t size) {
    void* p = malloc(size == 0 ? 1 : size);
    if (!p) {
        aster_panic("out of memory", __FILE__, __LINE__);
    }
    return p;
}

static inline void* aster_realloc(void* ptr, size_t size) {
    void* p = realloc(ptr, size == 0 ? 1 : size);
    if (!p) {
        aster_panic("out of memory", __FILE__, __LINE__);
    }
    return p;
}

static inline void aster_free(void* ptr) {
    free(ptr);
}

typedef struct {
    size_t size;
    size_t align;
    void (*drop)(void* self);
} AsterTypeInfo;

static inline void aster_drop_any(const AsterTypeInfo* ti, void* ptr) {
    if (ti && ti->drop) {
        ti->drop(ptr);
    }
}

// --- OS-Thread Parallelism (v0.1: pthread + C11 stdatomic) ---

typedef struct {
    pthread_t tid;
    int32_t (*fn)(void*);
    void* arg;
    int32_t result;
} AsterThread;

static inline void* aster_thread_entry(void* raw) {
    AsterThread* t = (AsterThread*)raw;
    t->result = t->fn(t->arg);
    if (t->arg) {
        free(t->arg);
    }
    return NULL;
}

static inline void* aster_thread_spawn_raw(const AsterTypeInfo* ti, int32_t (*fn)(void*), const void* arg) {
    AsterThread* t = (AsterThread*)aster_alloc(sizeof(AsterThread));
    t->fn = fn;
    t->result = 0;
    if (ti && ti->size > 0 && arg) {
        t->arg = aster_alloc(ti->size);
        memcpy(t->arg, arg, ti->size);
    } else {
        t->arg = NULL;
    }
    if (pthread_create(&t->tid, NULL, aster_thread_entry, t) != 0) {
        aster_panic("pthread_create failed", __FILE__, __LINE__);
    }
    return (void*)t;
}

static inline int32_t aster_thread_join_raw(void* raw) {
    AsterThread* t = (AsterThread*)raw;
    if (pthread_join(t->tid, NULL) != 0) {
        aster_panic("pthread_join failed", __FILE__, __LINE__);
    }
    int32_t res = t->result;
    free(t);
    return res;
}

// --- Mutex<i32> ---

typedef struct {
    pthread_mutex_t mu;
    int32_t val;
} AsterMutexI32;

static inline void* aster_mutex_i32_new(int32_t init) {
    AsterMutexI32* m = (AsterMutexI32*)aster_alloc(sizeof(AsterMutexI32));
    pthread_mutex_init(&m->mu, NULL);
    m->val = init;
    return (void*)m;
}

static inline int32_t aster_mutex_i32_add(void* raw, int32_t delta) {
    AsterMutexI32* m = (AsterMutexI32*)raw;
    pthread_mutex_lock(&m->mu);
    m->val += delta;
    int32_t v = m->val;
    pthread_mutex_unlock(&m->mu);
    return v;
}

static inline int32_t aster_mutex_i32_get(void* raw) {
    AsterMutexI32* m = (AsterMutexI32*)raw;
    pthread_mutex_lock(&m->mu);
    int32_t v = m->val;
    pthread_mutex_unlock(&m->mu);
    return v;
}

static inline void aster_mutex_i32_free(void* raw) {
    AsterMutexI32* m = (AsterMutexI32*)raw;
    pthread_mutex_destroy(&m->mu);
    free(m);
}

// --- Bounded MPMC Channel<i32> ---

typedef struct {
    pthread_mutex_t mu;
    pthread_cond_t not_empty;
    pthread_cond_t not_full;
    int32_t* buf;
    size_t cap;
    size_t head;
    size_t tail;
    size_t count;
} AsterChanI32;

static inline void* aster_chan_i32_new(size_t cap) {
    if (cap == 0) cap = 1;
    AsterChanI32* c = (AsterChanI32*)aster_alloc(sizeof(AsterChanI32));
    pthread_mutex_init(&c->mu, NULL);
    pthread_cond_init(&c->not_empty, NULL);
    pthread_cond_init(&c->not_full, NULL);
    c->buf = (int32_t*)aster_alloc(sizeof(int32_t) * cap);
    c->cap = cap;
    c->head = 0;
    c->tail = 0;
    c->count = 0;
    return (void*)c;
}

static inline void aster_chan_i32_send(void* raw, int32_t val) {
    AsterChanI32* c = (AsterChanI32*)raw;
    pthread_mutex_lock(&c->mu);
    while (c->count == c->cap) {
        pthread_cond_wait(&c->not_full, &c->mu);
    }
    c->buf[c->tail] = val;
    c->tail = (c->tail + 1) % c->cap;
    c->count++;
    pthread_cond_signal(&c->not_empty);
    pthread_mutex_unlock(&c->mu);
}

static inline int32_t aster_chan_i32_recv(void* raw) {
    AsterChanI32* c = (AsterChanI32*)raw;
    pthread_mutex_lock(&c->mu);
    while (c->count == 0) {
        pthread_cond_wait(&c->not_empty, &c->mu);
    }
    int32_t val = c->buf[c->head];
    c->head = (c->head + 1) % c->cap;
    c->count--;
    pthread_cond_signal(&c->not_full);
    pthread_mutex_unlock(&c->mu);
    return val;
}

static inline void aster_chan_i32_free(void* raw) {
    AsterChanI32* c = (AsterChanI32*)raw;
    pthread_mutex_destroy(&c->mu);
    pthread_cond_destroy(&c->not_empty);
    pthread_cond_destroy(&c->not_full);
    free(c->buf);
    free(c);
}

// --- Atomic<i64> (C11 stdatomic) ---

typedef struct {
    _Atomic int64_t val;
} AsterAtomicI64;

static inline void* aster_atomic_i64_new(int64_t init) {
    AsterAtomicI64* a = (AsterAtomicI64*)aster_alloc(sizeof(AsterAtomicI64));
    atomic_init(&a->val, init);
    return (void*)a;
}

static inline int64_t aster_atomic_i64_add(void* raw, int64_t delta) {
    AsterAtomicI64* a = (AsterAtomicI64*)raw;
    return atomic_fetch_add(&a->val, delta);
}

static inline int64_t aster_atomic_i64_load(void* raw) {
    AsterAtomicI64* a = (AsterAtomicI64*)raw;
    return atomic_load(&a->val);
}

static inline void aster_atomic_i64_free(void* raw) {
    free(raw);
}

#endif // ASTER_RUNTIME_H
