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

/* A non-escaping closure: `fn` is the lifted body (cast back to its real type at each call) and
   `env` points at the creator's stack frame. See docs/slices/08-closures.md. */
typedef struct {
    void (*fn)(void);
    void* env;
} AsterClosure;

/* Slice<T> as seen by generic code: the same {pointer, length} layout as every Slice<X>, with an
   untyped element pointer. Elements are reached through the element's AsterTypeInfo size. */
#ifndef aster_Slice_void_DEFINED
#define aster_Slice_void_DEFINED
typedef struct {
    void* ptr;
    size_t len;
} aster_Slice_void;
#endif

static inline AsterStr aster_str_lit(const char* ptr, size_t len) {
    AsterStr s;
    s.ptr = ptr;
    s.len = len;
    return s;
}

static inline void aster_panic(const char* msg, const char* file, int line) {
    fflush(stdout);
    fprintf(stderr, "panic at %s:%d: %s\n", file, line, msg);
    abort();
}

/* Returns idx once checked, so generated code evaluates an index expression exactly once. */
static inline size_t aster_bounds_check(size_t idx, size_t len, const char* file, int line) {
    if (idx >= len) {
        fflush(stdout);
        fprintf(stderr, "panic at %s:%d: index %zu out of bounds (len %zu)\n", file, line, idx, len);
        abort();
    }
    return idx;
}

/* Integer division. C leaves x / 0 and MIN / -1 undefined: the first panics, the second wraps like the
   rest of Aster's integer arithmetic. */
#define ASTER_DIV_COMMON(T, name, MINUS_ONE_DIV, MINUS_ONE_REM) \
    static inline T aster_div_##name(T a, T b, const char* file, int line) { \
        if (b == 0) aster_panic("division by zero", file, line); \
        MINUS_ONE_DIV \
        return (T)(a / b); \
    } \
    static inline T aster_rem_##name(T a, T b, const char* file, int line) { \
        if (b == 0) aster_panic("remainder by zero", file, line); \
        MINUS_ONE_REM \
        return (T)(a % b); \
    }
#define ASTER_DIV_SIGNED(T, U, name) \
    ASTER_DIV_COMMON(T, name, if (b == -1) return (T)((U)0 - (U)a);, if (b == -1) return 0;)
#define ASTER_DIV_UNSIGNED(T, name) ASTER_DIV_COMMON(T, name, , )
ASTER_DIV_SIGNED(int8_t, uint8_t, i8)
ASTER_DIV_SIGNED(int16_t, uint16_t, i16)
ASTER_DIV_SIGNED(int32_t, uint32_t, i32)
ASTER_DIV_SIGNED(int64_t, uint64_t, i64)
ASTER_DIV_SIGNED(ptrdiff_t, size_t, isize)
ASTER_DIV_UNSIGNED(uint8_t, u8)
ASTER_DIV_UNSIGNED(uint16_t, u16)
ASTER_DIV_UNSIGNED(uint32_t, u32)
ASTER_DIV_UNSIGNED(uint64_t, u64)
ASTER_DIV_UNSIGNED(size_t, usize)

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

// --- std/io: length-aware output (fd 1 = stdout, fd 2 = stderr) ---

static inline FILE* aster_io_stream(int32_t fd) {
    return fd == 2 ? stderr : stdout;
}

// Writes `s` (and an optional trailing newline) with a single fwrite call so that a line
// printed from one thread is never interleaved with output from another thread.
static inline void aster_io_write(int32_t fd, AsterStr s, bool nl) {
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

static inline void aster_io_write_i64(int32_t fd, int64_t v, bool nl) {
    FILE* f = aster_io_stream(fd);
    if (nl) {
        fprintf(f, "%lld\n", (long long)v);
    } else {
        fprintf(f, "%lld", (long long)v);
    }
}

static inline void aster_io_write_u64(int32_t fd, uint64_t v, bool nl) {
    FILE* f = aster_io_stream(fd);
    if (nl) {
        fprintf(f, "%llu\n", (unsigned long long)v);
    } else {
        fprintf(f, "%llu", (unsigned long long)v);
    }
}

static inline void aster_io_flush(void) {
    fflush(stdout);
    fflush(stderr);
}

// --- std/mem: raw allocation helpers (aster_alloc / aster_realloc / aster_free are above) ---

static inline void* aster_mem_alloc_zeroed(size_t size) {
    void* p = calloc(size == 0 ? 1 : size, 1);
    if (!p) {
        aster_panic("out of memory", __FILE__, __LINE__);
    }
    return p;
}

// Grows or shrinks a block from old_size to new_size bytes, zero-filling any new tail.
static inline void* aster_mem_realloc_zeroed(void* ptr, size_t old_size, size_t new_size) {
    void* p = aster_realloc(ptr, new_size);
    if (new_size > old_size) {
        memset((uint8_t*)p + old_size, 0, new_size - old_size);
    }
    return p;
}

static inline void aster_mem_copy(void* dst, const void* src, size_t n) {
    if (n > 0) {
        memmove(dst, src, n);
    }
}

static inline void aster_mem_set(void* dst, uint8_t v, size_t n) {
    if (n > 0) {
        memset(dst, v, n);
    }
}

static inline uint8_t aster_mem_load_u8(const void* p, size_t i) {
    return ((const uint8_t*)p)[i];
}

static inline void aster_mem_store_u8(void* p, size_t i, uint8_t v) {
    ((uint8_t*)p)[i] = v;
}

#endif // ASTER_RUNTIME_H
