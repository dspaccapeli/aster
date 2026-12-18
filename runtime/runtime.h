#ifndef ASTER_RUNTIME_H
#define ASTER_RUNTIME_H

/* POSIX and BSD interfaces (clock_gettime, getaddrinfo, MAP_ANONYMOUS, ...), which glibc hides under a strict
   -std=c11. Every generated file and every C file of the runtime includes this header before any other. */
#ifndef _DEFAULT_SOURCE
#define _DEFAULT_SOURCE 1
#endif

#include <pthread.h>
#include <sched.h>
#include <stdatomic.h>
#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>
#include <unistd.h>

/* Text made while the program runs lives in a block that counts the str values pointing at it, and is
   freed when the count reaches zero. Text never changes, so a block can be shared, also between threads.
   Literals and constants have no block. The text is followed by a zero byte, for C functions. */
typedef struct {
    _Atomic size_t count;
    char bytes[];
} AsterTextBlock;

typedef struct {
    const char* ptr;
    size_t len;
    AsterTextBlock* block;
} AsterStr;

/* A non-escaping closure: `fn` is the lifted body (cast back to its real type at each call) and
   `env` points at the creator's stack frame. See docs/slices/08-closures.md. */
typedef struct {
    void (*fn)(void);
    void* env;
} AsterClosure;

/* A closure that owns its captures (`owned fn` or `once fn`): `env` is a heap block holding them, or NULL if there
   are none, and `drop_env` drops them and frees it. A once fn's body takes the captures and frees `env` itself, so
   calling one uses it up. The first two fields match AsterClosure, so an owned fn can be lent as a scoped fn. */
typedef struct {
    void (*fn)(void);
    void* env;
    void (*drop_env)(void*);
} AsterOwnedClosure;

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
    s.block = NULL;
    return s;
}

_Noreturn static inline void aster_panic(const char* msg, const char* file, int line) {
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

/* Shifts. C leaves a count that is negative or not less than the width undefined: the first panics, the
   second shifts every bit out. */
static inline uint64_t aster_shift_count(int64_t n, const char* file, int line) {
    if (n < 0) aster_panic("shift by a negative number", file, line);
    return (uint64_t)n;
}
#define ASTER_INT_OPS(T, name, MIN, MAX, LOW, HIGH) \
    static inline T aster_shl_##name(T a, uint64_t n) { \
        return n >= sizeof(T) * 8 ? (T)0 : (T)((uint64_t)a << n); \
    } \
    static inline T aster_shr_##name(T a, uint64_t n) { \
        return (T)(a >> (n >= sizeof(T) * 8 ? sizeof(T) * 8 - 1 : n)) >> (n >= sizeof(T) * 8); \
    } \
    /* Float to integer: rounds toward zero, and clamps what does not fit. NaN becomes 0. LOW and HIGH are \
       the limits as doubles; HIGH is one past MAX. */ \
    static inline T aster_f2i_##name(double v) { \
        if (v != v) return 0; \
        if (v <= LOW) return MIN; \
        if (v >= HIGH) return MAX; \
        return (T)v; \
    }
ASTER_INT_OPS(int8_t, i8, INT8_MIN, INT8_MAX, -128.0, 128.0)
ASTER_INT_OPS(int16_t, i16, INT16_MIN, INT16_MAX, -32768.0, 32768.0)
ASTER_INT_OPS(int32_t, i32, INT32_MIN, INT32_MAX, -2147483648.0, 2147483648.0)
ASTER_INT_OPS(int64_t, i64, INT64_MIN, INT64_MAX, -9223372036854775808.0, 9223372036854775808.0)
#if SIZE_MAX > UINT32_MAX
ASTER_INT_OPS(ptrdiff_t, isize, PTRDIFF_MIN, PTRDIFF_MAX, -9223372036854775808.0, 9223372036854775808.0)
#else
ASTER_INT_OPS(ptrdiff_t, isize, PTRDIFF_MIN, PTRDIFF_MAX, -2147483648.0, 2147483648.0)
#endif
ASTER_INT_OPS(uint8_t, u8, 0, UINT8_MAX, 0.0, 256.0)
ASTER_INT_OPS(uint16_t, u16, 0, UINT16_MAX, 0.0, 65536.0)
ASTER_INT_OPS(uint32_t, u32, 0, UINT32_MAX, 0.0, 4294967296.0)
ASTER_INT_OPS(uint64_t, u64, 0, UINT64_MAX, 0.0, 18446744073709551616.0)
#if SIZE_MAX > UINT32_MAX
ASTER_INT_OPS(size_t, usize, 0, SIZE_MAX, 0.0, 18446744073709551616.0)
#else
ASTER_INT_OPS(size_t, usize, 0, SIZE_MAX, 0.0, 4294967296.0)
#endif

/* --- Hashing (the Hash trait) ---
   Hashes depend on a seed chosen when the program starts, so that someone who chooses a program's keys cannot
   make them collide on purpose. The seed is defined next to `main`. Text is hashed with SipHash-1-3, as in Rust;
   numbers with a seeded mixing function. */
extern uint64_t aster_hash_seed;

static inline void aster_hash_init(void) {
    uint64_t s = 0;
#if defined(__APPLE__) || defined(__FreeBSD__) || defined(__OpenBSD__) || defined(__NetBSD__)
    arc4random_buf(&s, sizeof s);
#else
    FILE* f = fopen("/dev/urandom", "rb");
    if (f) {
        if (fread(&s, 1, sizeof s, f) != sizeof s) {
            s = 0;
        }
        fclose(f);
    }
    s ^= (uint64_t)time(NULL) ^ (uint64_t)(uintptr_t)&s;
#endif
    aster_hash_seed = s;
}

static inline uint64_t aster_hash_fin(uint64_t x) {
    x ^= x >> 30;
    x *= 0xbf58476d1ce4e5b9ULL;
    x ^= x >> 27;
    x *= 0x94d049bb133111ebULL;
    x ^= x >> 31;
    return x;
}

static inline uint64_t aster_hash_u64(uint64_t v) {
    return aster_hash_fin(v ^ aster_hash_seed);
}

/* Combines the hash so far with the next part's, for structs and enums. */
static inline uint64_t aster_hash_mix(uint64_t h, uint64_t v) {
    return aster_hash_fin((h ^ aster_hash_seed) * 0x9E3779B97F4A7C15ULL + v);
}

#define ASTER_ROTL(x, b) (uint64_t)(((x) << (b)) | ((x) >> (64 - (b))))
#define ASTER_SIPROUND \
    do { \
        v0 += v1; v1 = ASTER_ROTL(v1, 13); v1 ^= v0; v0 = ASTER_ROTL(v0, 32); \
        v2 += v3; v3 = ASTER_ROTL(v3, 16); v3 ^= v2; \
        v0 += v3; v3 = ASTER_ROTL(v3, 21); v3 ^= v0; \
        v2 += v1; v1 = ASTER_ROTL(v1, 17); v1 ^= v2; v2 = ASTER_ROTL(v2, 32); \
    } while (0)

static inline uint64_t aster_hash_bytes(const char* p, size_t n) {
    uint64_t k0 = aster_hash_seed, k1 = aster_hash_fin(aster_hash_seed + 1);
    uint64_t v0 = 0x736f6d6570736575ULL ^ k0, v1 = 0x646f72616e646f6dULL ^ k1;
    uint64_t v2 = 0x6c7967656e657261ULL ^ k0, v3 = 0x7465646279746573ULL ^ k1;
    const unsigned char* in = (const unsigned char*)p;
    size_t i = 0;
    for (; i + 8 <= n; i += 8) {
        uint64_t m = 0;
        for (int j = 0; j < 8; j++) {
            m |= (uint64_t)in[i + j] << (8 * j);
        }
        v3 ^= m;
        ASTER_SIPROUND;
        v0 ^= m;
    }
    uint64_t last = (uint64_t)n << 56;
    for (int j = 0; i + j < n; j++) {
        last |= (uint64_t)in[i + j] << (8 * j);
    }
    v3 ^= last;
    ASTER_SIPROUND;
    v0 ^= last;
    v2 ^= 0xff;
    ASTER_SIPROUND;
    ASTER_SIPROUND;
    ASTER_SIPROUND;
    return v0 ^ v1 ^ v2 ^ v3;
}

static inline bool aster_str_eq(AsterStr a, AsterStr b) {
    return a.len == b.len && (a.len == 0 || memcmp(a.ptr, b.ptr, a.len) == 0);
}

/* Writes the shortest decimal that reads back as the same number. */
#define ASTER_FLOAT_BUF 48
static inline void aster_format_float(char* buf, double v, bool single) {
    if (v != v || v - v != 0) {
        strcpy(buf, v != v ? "nan" : v < 0 ? "-inf" : "inf");
        return;
    }
    int digits = 1;
    for (; digits <= 17; digits++) {
        snprintf(buf, ASTER_FLOAT_BUF, "%.*e", digits - 1, v);
        if (single ? strtof(buf, NULL) == (float)v : strtod(buf, NULL) == v) break;
    }
    int exp = atoi(strchr(buf, 'e') + 1);
    if (exp >= -5 && exp < 21) { /* otherwise keep the exponent */
        int decimals = digits - 1 - exp;
        snprintf(buf, ASTER_FLOAT_BUF, "%.*f", decimals > 0 ? decimals : 0, v);
    }
}

static inline void aster_print_float(double v, bool single) {
    char buf[ASTER_FLOAT_BUF];
    aster_format_float(buf, v, single);
    fputs(buf, stdout);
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

/* The size of n elements. A product that does not fit would allocate too little for what follows. */
static inline size_t aster_array_size(size_t n, size_t size, const char* file, int line) {
    if (size != 0 && n > PTRDIFF_MAX / size) aster_panic("allocation too large", file, line);
    return n * size;
}

static inline void aster_free(void* ptr) {
    free(ptr);
}

/* Pointer offset and block copy helpers for Ptr<T>: avoid C11 UB on NULL + 0 and memmove(..., 0). */
static inline void* aster_ptr_add(void* p, size_t n, size_t elem_size) {
    return n == 0 ? p : (void*)((char*)p + n * elem_size);
}

static inline void aster_ptr_copy_from(void* dst, const void* src, size_t n, size_t elem_size) {
    if (n > 0) {
        memmove(dst, src, n * elem_size);
    }
}

/* A copy of a str: the same text, counted once more. */
static inline AsterStr aster_str_retain(AsterStr s) {
    if (s.block) {
        atomic_fetch_add_explicit(&s.block->count, 1, memory_order_relaxed);
    }
    return s;
}

static inline void aster_str_drop(AsterStr* s) {
    if (s->block && atomic_fetch_sub_explicit(&s->block->count, 1, memory_order_acq_rel) == 1) {
        free(s->block);
    }
}

/* New text: a copy of the len bytes at src, in a block of its own. */
static inline AsterStr aster_str_from_bytes(const uint8_t* src, size_t len) {
    if (len == 0) {
        return aster_str_lit("", 0);
    }
    if (len > SIZE_MAX - sizeof(AsterTextBlock) - 1) {
        aster_panic("allocation too large", __FILE__, __LINE__);
    }
    AsterTextBlock* b = (AsterTextBlock*)aster_alloc(sizeof(AsterTextBlock) + len + 1);
    atomic_init(&b->count, 1);
    memcpy(b->bytes, src, len);
    b->bytes[len] = 0;
    AsterStr s;
    s.ptr = b->bytes;
    s.len = len;
    s.block = b;
    return s;
}

/* A type's descriptor, which generic code receives for each type parameter. drop receives the descriptor itself,
   so a type put together at run time can reach its parts' descriptors through its layout. */
typedef struct AsterTypeInfo AsterTypeInfo;
typedef struct AsterLayout AsterLayout;
struct AsterTypeInfo {
    size_t size;
    size_t align;
    void (*drop)(const AsterTypeInfo* self, void* value); /* NULL: nothing to drop */
    const AsterLayout* layout;                            /* NULL unless a generic struct or enum instance */
};

/* Where the parts of a generic struct or enum instance are, for code that only knows its type arguments' descriptors.
   off[i] is field i of a struct; for an enum, off[0] is where every payload starts (the tag is at 0). args are the
   descriptors of the fields (struct) or payloads (enum, NULL for a variant without one). */
struct AsterLayout {
    size_t n;
    const size_t* off;
    const AsterTypeInfo* const* args;
};

/* Descriptors of the types whose layout is the same whatever they point at or hold: pointers (and fn values), slices
   and closures. Generic code uses them to lay out a struct with such a field. */
static const AsterTypeInfo aster_ti_ptr = { sizeof(void*), _Alignof(void*), NULL, NULL };
static const AsterTypeInfo aster_ti_slice = { sizeof(aster_Slice_void), _Alignof(aster_Slice_void), NULL, NULL };
/* What a closure that returns nothing gives for a type parameter, as in `m.lock(|c| { c.n += 1 })`: one unused byte. */
static const AsterTypeInfo aster_ti_void = { 1, 1, NULL, NULL };
static const AsterTypeInfo aster_ti_closure = { sizeof(AsterClosure), _Alignof(AsterClosure), NULL, NULL };

static inline void aster_owned_fn_drop(AsterOwnedClosure* c) {
    if (c->drop_env) {
        c->drop_env(c->env);
    }
}
static inline void aster_owned_fn_drop_ti(const AsterTypeInfo* ti, void* p) {
    (void)ti;
    aster_owned_fn_drop((AsterOwnedClosure*)p);
}
static const AsterTypeInfo aster_ti_owned_fn = { sizeof(AsterOwnedClosure), _Alignof(AsterOwnedClosure), aster_owned_fn_drop_ti, NULL };

static inline size_t aster_align_up(size_t n, size_t a) {
    return (n + a - 1) & ~(a - 1);
}

/* The layout C gives a struct whose fields have descriptors f[0..n): offsets go to off, the alignment to *align, and the
   size is returned. An empty struct holds one byte, as the generated C declares it. */
static inline size_t aster_layout_struct(const AsterTypeInfo* const* f, size_t n, size_t* off, size_t* align) {
    size_t size = 0, al = 1;
    for (size_t i = 0; i < n; i++) {
        size = aster_align_up(size, f[i]->align);
        off[i] = size;
        size += f[i]->size;
        if (f[i]->align > al) al = f[i]->align;
    }
    if (n == 0) size = 1;
    *align = al;
    return aster_align_up(size, al);
}

/* The layout C gives an enum: a uint32_t tag, then a union of the payloads p[0..n) (NULL for a variant without one).
   The payloads' offset goes to *payload_off, the alignment to *align, and the size is returned. */
static inline size_t aster_layout_enum(const AsterTypeInfo* const* p, size_t n, size_t* payload_off, size_t* align) {
    size_t usize = 0, ual = 1;
    bool any = false;
    for (size_t i = 0; i < n; i++) {
        if (!p[i]) continue;
        any = true;
        if (p[i]->size > usize) usize = p[i]->size;
        if (p[i]->align > ual) ual = p[i]->align;
    }
    size_t al = ual > _Alignof(uint32_t) ? ual : _Alignof(uint32_t);
    *align = al;
    if (!any) {
        *payload_off = sizeof(uint32_t);
        return sizeof(uint32_t);
    }
    *payload_off = aster_align_up(sizeof(uint32_t), ual);
    return aster_align_up(*payload_off + aster_align_up(usize, ual), al);
}

/* Drops an enum value known through its descriptor: the payload of the variant its tag names, if any. */
static inline void aster_drop_enum(const AsterTypeInfo* ti, void* value) {
    const AsterTypeInfo* p = ti->layout->args[*(const uint32_t*)value];
    if (p && p->drop) {
        p->drop(p, (char*)value + ti->layout->off[0]);
    }
}

static inline void aster_drop_any(const AsterTypeInfo* ti, void* ptr) {
    if (ti && ti->drop) {
        ti->drop(ti, ptr);
    }
}

// --- OS-Thread Parallelism (v0.1: pthread + C11 stdatomic) ---

typedef struct {
    pthread_t tid;
    AsterOwnedClosure fn_once;
    void* result_slot;
    const AsterTypeInfo* result_ti;
    atomic_int refs; /* the running thread and its handle: the last to let go frees this */
    bool joined;     /* only the handle's owner reads and writes it */
    bool taken;      /* set to true by join() after pthread_join */
} AsterThread;

static inline void aster_thread_unref(AsterThread* t) {
    if (atomic_fetch_sub_explicit(&t->refs, 1, memory_order_acq_rel) == 1) {
        if (!t->taken && t->result_slot && t->result_ti) {
            aster_drop_any(t->result_ti, t->result_slot);
        }
        free(t->result_slot);
        free(t);
    }
}

static inline void* aster_thread_entry(void* raw) {
    AsterThread* t = (AsterThread*)raw;
    ((void (*)(void*, void*))t->fn_once.fn)(t->fn_once.env, t->result_slot);
    aster_thread_unref(t);
    return NULL;
}

static inline void* aster_thread_spawn_any(const void* f_ptr, void* slot, const void* ti) {
    AsterThread* t = (AsterThread*)aster_alloc(sizeof(AsterThread));
    memcpy(&t->fn_once, f_ptr, sizeof(AsterOwnedClosure));
    t->result_slot = slot;
    t->result_ti = (const AsterTypeInfo*)ti;
    t->joined = false;
    t->taken = false;
    atomic_init(&t->refs, 2);
    if (pthread_create(&t->tid, NULL, aster_thread_entry, t) != 0) {
        aster_panic("pthread_create failed", __FILE__, __LINE__);
    }
    return (void*)t;
}

static inline void aster_thread_join_any(void* raw) {
    AsterThread* t = (AsterThread*)raw;
    if (pthread_join(t->tid, NULL) != 0) {
        aster_panic("pthread_join failed", __FILE__, __LINE__);
    }
    t->joined = true;
    t->taken = true;
}

/* A JoinHandle goes: a thread nobody joined is detached, so the system reclaims it when it ends. */
static inline void aster_thread_release(void* raw) {
    AsterThread* t = (AsterThread*)raw;
    if (!t->joined) {
        pthread_detach(t->tid);
    }
    aster_thread_unref(t);
}

/* thread.join: runs f here and g on another thread, and returns when both are done. Both may borrow the caller's
   variables, since neither outlives the call. While as many join threads run as there are CPUs, g runs here after f
   instead, so nested joins do not start more threads than can run. Defined once in runtime/task.c. */
extern atomic_int aster_join_threads;

static inline void aster_call_scoped(AsterClosure c) {
    ((void (*)(void*))c.fn)(c.env);
}

static inline void* aster_join_entry(void* p) {
    aster_call_scoped(*(AsterClosure*)p);
    return NULL;
}

int aster_cpu_count(void);

void aster_thread_join_both(AsterClosure f, AsterClosure g);

// --- Waiting: tasks and threads alike (runtime/task.c) ---
//
// Whatever waits (a channel, a Mutex, select, Task.join) puts a parker on a wait list under its lock and parks. A task
// parks by switching away from its stack; a plain thread by a condition variable. Whoever finds a parker on a list,
// holding that list's lock, may unpark it; the first unpark wins. A parker is taken off every list before it goes.

typedef struct AsterTask AsterTask;

typedef struct AsterParker {
    _Atomic int woken;
    AsterTask* task; /* NULL: a plain thread, which waits on mu and cv */
    uintptr_t id;    /* aster_exec_id() of who waits */
    pthread_mutex_t mu;
    pthread_cond_t cv;
    struct AsterParker* next; /* on a wait list */
    bool listed;              /* still on it: whoever takes it off clears this, holding the list's lock */
    int64_t deadline;
    bool in_timer;
    bool timed_out;
    struct AsterParker* timer_next;
} AsterParker;

void aster_parker_init(AsterParker* p);
void aster_parker_destroy(AsterParker* p);
/* Waits until unparked, or until deadline (aster_now_ms; -1 for none), and returns false if the deadline passed.
   held, if not NULL, is unlocked once an unpark can no longer be missed; it is not locked again. */
bool aster_park(AsterParker* p, pthread_mutex_t* held, int64_t deadline);
bool aster_unpark(AsterParker* p);
/* The running task, or else the running thread. */
uintptr_t aster_exec_id(void);
bool aster_in_task(void); /* running as a task that can switch away, not as a thread */

void* aster_task_spawn_any(const void* f_ptr, void* slot, const void* ti);
void aster_task_join_any(void* t);
void aster_task_release(void* t);
void aster_task_sleep_ms(int64_t ms);
void aster_task_yield(void);

/* --- std/net (runtime/net.c): TCP sockets whose waits park a task. Negative results are error codes. --- */
int32_t aster_net_listen(AsterStr host, uint16_t port);
int32_t aster_net_accept(int32_t fd);
int32_t aster_net_accept_timeout(int32_t fd, int64_t timeout_ms);
int32_t aster_net_connect(AsterStr host, uint16_t port);
int32_t aster_net_connect_timeout(AsterStr host, uint16_t port, int64_t timeout_ms);
int64_t aster_net_read(int32_t fd, void* buf, size_t n);
int64_t aster_net_read_timeout(int32_t fd, void* buf, size_t n, int64_t timeout_ms);
int64_t aster_net_write(int32_t fd, AsterStr s);
int64_t aster_net_write_timeout(int32_t fd, AsterStr s, int64_t timeout_ms);
int32_t aster_net_shutdown(int32_t fd, int32_t how);
bool aster_net_is_timeout(int32_t code);
void aster_net_close(int32_t fd);
int32_t aster_net_local_port(int32_t fd);
AsterStr aster_net_error_text(int32_t code);
AsterStr aster_net_bytes(const void* buf, size_t n);

/* --- OS and filesystem (runtime/os.c) --- */

extern int aster_argc;
extern char** aster_argv;
size_t aster_os_argc(void);
AsterStr aster_os_arg(size_t i);
uint8_t* aster_os_env_fetch(AsterStr name);
int32_t aster_os_env_set(AsterStr name, AsterStr value);
int32_t aster_os_env_unset(AsterStr name);
uint8_t* aster_os_cwd_fetch(void);
int32_t aster_os_chdir(AsterStr path);
void aster_os_exit(int32_t code);
AsterStr aster_os_take_cstr(uint8_t* p);
int32_t aster_os_last_error(void);
AsterStr aster_os_error_text(int32_t code);

int32_t aster_fs_open(AsterStr path, int32_t mode);
int64_t aster_fs_read(int32_t fd, void* buf, size_t n);
int64_t aster_fs_write(int32_t fd, AsterStr s);
int64_t aster_fs_seek(int32_t fd, int64_t offset, int32_t whence);
int32_t aster_fs_sync(int32_t fd);
void aster_fs_close(int32_t fd);
int32_t aster_fs_stat(AsterStr path, int64_t* out);
int32_t aster_fs_fstat(int32_t fd, int64_t* out);
int32_t aster_fs_remove(AsterStr path);
int32_t aster_fs_remove_dir(AsterStr path);
int32_t aster_fs_rename(AsterStr from, AsterStr to);
int32_t aster_fs_mkdir(AsterStr path);
void* aster_fs_dir_open(AsterStr path);
uint8_t* aster_fs_dir_next(void* dir);
void aster_fs_dir_close(void* dir);

uint64_t aster_time_monotonic_ns(void);
void aster_time_realtime(int64_t* secs_out, uint32_t* nanos_out);
void aster_time_sleep_ns(uint64_t ns);

// --- std/sync: shared blocks behind Mutex<T>, Shared<T>, Atomic and channel handles ---
//
// Each block starts with the count of handles that reach it. A handle's clone adds one; dropping a handle takes one
// away, and the Aster code frees what the block holds when aster_handle_release says it was the last.

typedef struct {
    atomic_size_t handles;
} AsterHandleBlock;

static inline void* aster_handle_new(size_t size) {
    AsterHandleBlock* b = (AsterHandleBlock*)aster_alloc(size);
    memset(b, 0, size);
    atomic_init(&b->handles, 1);
    return b;
}

static inline void aster_handle_retain(void* raw) {
    atomic_fetch_add_explicit(&((AsterHandleBlock*)raw)->handles, 1, memory_order_relaxed);
}

/* True when the last handle is gone: the caller frees what the block holds, then the block. acq_rel rather than a
   release plus an acquire fence on the last one: the same guarantee, and ThreadSanitizer does not model fences. */
static inline bool aster_handle_release(void* raw) {
    return atomic_fetch_sub_explicit(&((AsterHandleBlock*)raw)->handles, 1, memory_order_acq_rel) == 1;
}

static inline void* aster_shared_new(void) {
    return aster_handle_new(sizeof(AsterHandleBlock));
}

static inline void aster_shared_free(void* raw) {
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

static inline void* aster_mutex_new(void) {
    AsterMutexBlock* m = (AsterMutexBlock*)aster_handle_new(sizeof(AsterMutexBlock));
    pthread_mutex_init(&m->guard, NULL);
    return m;
}

static inline void aster_mutex_lock(void* raw) {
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

static inline void aster_mutex_unlock(void* raw) {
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

static inline void aster_mutex_free(void* raw) {
    AsterMutexBlock* m = (AsterMutexBlock*)raw;
    pthread_mutex_destroy(&m->guard);
    free(m);
}

typedef struct {
    atomic_size_t handles;
    _Atomic(int64_t) value;
} AsterAtomicBlock;

static inline void* aster_atomic_new(int64_t init) {
    AsterAtomicBlock* a = (AsterAtomicBlock*)aster_handle_new(sizeof(AsterAtomicBlock));
    atomic_init(&a->value, init);
    return a;
}

static inline int64_t aster_atomic_load(void* raw) {
    return atomic_load(&((AsterAtomicBlock*)raw)->value);
}

static inline void aster_atomic_store(void* raw, int64_t v) {
    atomic_store(&((AsterAtomicBlock*)raw)->value, v);
}

/* Returns the new value, as Go's atomic Add does. */
static inline int64_t aster_atomic_add(void* raw, int64_t delta) {
    int64_t old = atomic_fetch_add(&((AsterAtomicBlock*)raw)->value, delta);
    return (int64_t)((uint64_t)old + (uint64_t)delta);
}

static inline bool aster_atomic_compare_exchange(void* raw, int64_t expected, int64_t desired) {
    return atomic_compare_exchange_strong(&((AsterAtomicBlock*)raw)->value, &expected, desired);
}

static inline void aster_atomic_free(void* raw) {
    free(raw);
}

/* One select's parker on one channel's list. */
typedef struct AsterSelNode {
    AsterParker* w;
    struct AsterSelNode* next;
} AsterSelNode;

/* A channel: a lock-free ring of stamped slots, ported from Rust's bounded channel (library/std/src/sync/mpmc/array.rs,
   from crossbeam-channel; Copyright the Rust Project Developers and the Crossbeam Project Developers, MIT/Apache-2.0).
   The values live in the Aster side's buffer: C claims a slot and gives its index, Aster moves the value, and a second
   call publishes the slot's stamp. head and tail each hold an index (below mark) and a lap (from one_lap up); a slot's
   stamp is tail + 1 once filled on that lap, and head + one_lap once emptied. The mark bit in tail ends the channel:
   the last sender or the last receiver is gone (a sender made later clears it again). The lock is only for the
   waiters' lists and the counts of handles. */
typedef struct {
    atomic_size_t handles;
    atomic_size_t refs; /* 1 for the Aster handle group + 1 per select currently referencing this block */
    char pad0[64];
    _Atomic size_t head; /* receivers take from here */
    char pad1[64];
    _Atomic size_t tail; /* senders put here */
    char pad2[64];
    _Atomic size_t* stamps;
    size_t cap, one_lap, mark;
    _Atomic size_t recv_waiting; /* parkers on recv_waiters, and selects: nonzero means a sender must wake one */
    _Atomic size_t send_waiting;
    pthread_mutex_t mu;
    AsterParker* recv_waiters; /* waiting for a value */
    AsterParker* send_waiters; /* waiting for room */
    AsterSelNode* selects;      /* the selects waiting for a value or the end of the stream */
    AsterSelNode* send_selects; /* the selects waiting for room to send or the end of the stream */
    size_t senders;
    size_t receivers;
} AsterChanBlock;

/* Rust's Backoff: a short spin that doubles, then yielding the thread. */
static inline void aster_backoff(unsigned* step, bool heavy) {
    if (!heavy || *step <= 6) {
        unsigned n = 1u << (*step < 6 ? *step : 6);
        for (unsigned i = 0; i < n; i++) {
#if defined(__aarch64__)
            __asm__ volatile("yield");
#elif defined(__x86_64__)
            __asm__ volatile("pause");
#endif
        }
    } else {
        sched_yield();
    }
    if (*step <= 10) {
        (*step)++;
    }
}

static inline void* aster_chan_new(size_t cap) {
    if (cap == 0) {
        aster_panic("a channel needs a capacity of at least 1", __FILE__, __LINE__);
    }
    /* mark must stay a power of two >= cap + 1 with one_lap = mark * 2 fitting in size_t, and stamps must fit. */
    if (cap > (SIZE_MAX >> 2) || cap > PTRDIFF_MAX / sizeof(_Atomic size_t)) {
        aster_panic("channel capacity too large", __FILE__, __LINE__);
    }
    AsterChanBlock* c = (AsterChanBlock*)aster_handle_new(sizeof(AsterChanBlock));
    atomic_init(&c->refs, 1);
    atomic_init(&c->head, 0);
    atomic_init(&c->tail, 0);
    atomic_init(&c->recv_waiting, 0);
    atomic_init(&c->send_waiting, 0);
    size_t mark = 1;
    while (mark < cap + 1) {
        mark <<= 1;
    }
    c->cap = cap;
    c->mark = mark;
    c->one_lap = mark * 2;
    c->stamps = (_Atomic size_t*)aster_alloc(cap * sizeof(_Atomic size_t));
    for (size_t i = 0; i < cap; i++) {
        atomic_init(&c->stamps[i], i);
    }
    pthread_mutex_init(&c->mu, NULL);
    c->receivers = 1;
    return c;
}

/* Locks mu, first trying for a short while without sleeping: such a lock is held for a few instructions, and on
   macOS a contended pthread mutex goes to the kernel at once. Go's runtime locks spin the same way. */
static inline void aster_spin_lock(pthread_mutex_t* mu) {
    for (int i = 0; i < 64; i++) {
        if (pthread_mutex_trylock(mu) == 0) {
            return;
        }
#if defined(__aarch64__)
        __asm__ volatile("yield");
#elif defined(__x86_64__)
        __asm__ volatile("pause");
#endif
    }
    pthread_mutex_lock(mu);
}

/* With the channel's lock held: wakes and takes off the list the first waiter. */
static inline void aster_chan_wake_one(AsterParker** list, _Atomic size_t* count) {
    AsterParker* p = *list;
    if (p) {
        *list = p->next;
        p->next = NULL;
        p->listed = false;
        atomic_fetch_sub(count, 1);
        aster_unpark(p);
    }
}

/* With the channel's lock held: wakes every select waiting to recv on it. Lock order is always channel, then waiter. */
static inline void aster_chan_wake_selects(AsterChanBlock* c) {
    for (AsterSelNode* n = c->selects; n; n = n->next) {
        aster_unpark(n->w);
    }
}

/* With the channel's lock held: wakes every select waiting to send on it. */
static inline void aster_chan_wake_send_selects(AsterChanBlock* c) {
    for (AsterSelNode* n = c->send_selects; n; n = n->next) {
        aster_unpark(n->w);
    }
}

/* Wakes everyone waiting: the channel has ended for one side. */
static inline void aster_chan_wake_everyone(AsterChanBlock* c) {
    while (c->recv_waiters) {
        aster_chan_wake_one(&c->recv_waiters, &c->recv_waiting);
    }
    while (c->send_waiters) {
        aster_chan_wake_one(&c->send_waiters, &c->send_waiting);
    }
    aster_chan_wake_selects(c);
    aster_chan_wake_send_selects(c);
}

static inline void aster_chan_add(void* raw, bool sender) {
    AsterChanBlock* c = (AsterChanBlock*)raw;
    aster_handle_retain(c);
    pthread_mutex_lock(&c->mu);
    if (sender) {
        if (c->senders++ == 0 && c->receivers > 0) {
            /* The stream ended with the last sender, or never started: a new one opens it again. No sender exists to
               race with this, and receivers only read tail. */
            atomic_fetch_and(&c->tail, ~c->mark);
        }
    } else {
        c->receivers++;
    }
    pthread_mutex_unlock(&c->mu);
}

/* Takes away one end. When the last sender or receiver goes, the channel ends and those waiting wake up. */
static inline bool aster_chan_remove(void* raw, bool sender) {
    AsterChanBlock* c = (AsterChanBlock*)raw;
    pthread_mutex_lock(&c->mu);
    if (sender ? --c->senders == 0 : --c->receivers == 0) {
        atomic_fetch_or(&c->tail, c->mark);
        aster_chan_wake_everyone(c);
    }
    pthread_mutex_unlock(&c->mu);
    return aster_handle_release(c);
}

/* Claims a slot to fill: its index, -1 if the channel is full, or -2 if it has ended. Rust's start_send. */
static inline int64_t aster_chan_try_send(void* raw) {
    AsterChanBlock* c = (AsterChanBlock*)raw;
    unsigned step = 0;
    size_t tail = atomic_load_explicit(&c->tail, memory_order_relaxed);
    for (;;) {
        if (tail & c->mark) {
            return -2;
        }
        size_t index = tail & (c->mark - 1);
        size_t lap = tail & ~(c->one_lap - 1);
        size_t stamp = atomic_load_explicit(&c->stamps[index], memory_order_acquire);
        if (tail == stamp) {
            size_t next = index + 1 < c->cap ? tail + 1 : lap + c->one_lap;
            if (atomic_compare_exchange_weak_explicit(&c->tail, &tail, next, memory_order_seq_cst,
                                                      memory_order_relaxed)) {
                return (int64_t)index;
            }
            aster_backoff(&step, false);
        } else if (stamp + c->one_lap == tail + 1) {
            atomic_thread_fence(memory_order_seq_cst);
            size_t head = atomic_load_explicit(&c->head, memory_order_relaxed);
            if (head + c->one_lap == tail) {
                return -1;
            }
            aster_backoff(&step, false);
            tail = atomic_load_explicit(&c->tail, memory_order_relaxed);
        } else {
            aster_backoff(&step, true);
            tail = atomic_load_explicit(&c->tail, memory_order_relaxed);
        }
    }
}

/* The value is in slot index: hands it to the receivers, and wakes one if any waits. */
static inline void aster_chan_sent(void* raw, size_t index) {
    AsterChanBlock* c = (AsterChanBlock*)raw;
    size_t stamp = atomic_load_explicit(&c->stamps[index], memory_order_relaxed);
    atomic_store_explicit(&c->stamps[index], stamp + 1, memory_order_release);
    if (atomic_load_explicit(&c->recv_waiting, memory_order_seq_cst) != 0) {
        aster_spin_lock(&c->mu);
        aster_chan_wake_one(&c->recv_waiters, &c->recv_waiting);
        aster_chan_wake_selects(c);
        pthread_mutex_unlock(&c->mu);
    }
}

/* Claims a slot to empty: its index, -1 if the channel is empty, or -2 if it is empty and has ended. Rust's
   start_recv. */
static inline int64_t aster_chan_try_recv(void* raw) {
    AsterChanBlock* c = (AsterChanBlock*)raw;
    unsigned step = 0;
    size_t head = atomic_load_explicit(&c->head, memory_order_relaxed);
    for (;;) {
        size_t index = head & (c->mark - 1);
        size_t lap = head & ~(c->one_lap - 1);
        size_t stamp = atomic_load_explicit(&c->stamps[index], memory_order_acquire);
        if (head + 1 == stamp) {
            size_t next = index + 1 < c->cap ? head + 1 : lap + c->one_lap;
            if (atomic_compare_exchange_weak_explicit(&c->head, &head, next, memory_order_seq_cst,
                                                      memory_order_relaxed)) {
                return (int64_t)index;
            }
            aster_backoff(&step, false);
        } else if (stamp == head) {
            atomic_thread_fence(memory_order_seq_cst);
            size_t tail = atomic_load_explicit(&c->tail, memory_order_relaxed);
            if ((tail & ~c->mark) == head) {
                return (tail & c->mark) ? -2 : -1;
            }
            aster_backoff(&step, false);
            head = atomic_load_explicit(&c->head, memory_order_relaxed);
        } else {
            aster_backoff(&step, true);
            head = atomic_load_explicit(&c->head, memory_order_relaxed);
        }
    }
}

/* The value in slot index has been moved out: frees the slot for the senders, and wakes one if any waits. */
static inline void aster_chan_received(void* raw, size_t index) {
    AsterChanBlock* c = (AsterChanBlock*)raw;
    size_t stamp = atomic_load_explicit(&c->stamps[index], memory_order_relaxed);
    atomic_store_explicit(&c->stamps[index], stamp - 1 + c->one_lap, memory_order_release);
    if (atomic_load_explicit(&c->send_waiting, memory_order_seq_cst) != 0) {
        aster_spin_lock(&c->mu);
        aster_chan_wake_one(&c->send_waiters, &c->send_waiting);
        aster_chan_wake_send_selects(c);
        pthread_mutex_unlock(&c->mu);
    }
}

/* Whether a receiver would not have to wait: a value is queued or on its way, or the channel has ended. Its loads are
   sequentially consistent, as the count of waiters is, so a waiter that counted itself and then found the channel
   empty is seen by the sender that fills it. */
static inline bool aster_chan_recv_ready(AsterChanBlock* c) {
    size_t tail = atomic_load_explicit(&c->tail, memory_order_seq_cst);
    size_t head = atomic_load_explicit(&c->head, memory_order_seq_cst);
    return (tail & c->mark) || tail != head;
}

static inline bool aster_chan_send_ready(AsterChanBlock* c) {
    size_t tail = atomic_load_explicit(&c->tail, memory_order_seq_cst);
    size_t head = atomic_load_explicit(&c->head, memory_order_seq_cst);
    return (tail & c->mark) || head + c->one_lap != tail;
}

/* Waits for room or a value, unless there is some already. The caller tries again either way. */
static inline void aster_chan_wait(void* raw, bool for_room) {
    AsterChanBlock* c = (AsterChanBlock*)raw;
    AsterParker p;
    aster_parker_init(&p);
    AsterParker** list = for_room ? &c->send_waiters : &c->recv_waiters;
    _Atomic size_t* count = for_room ? &c->send_waiting : &c->recv_waiting;
    aster_spin_lock(&c->mu);
    p.next = *list; /* last in, first woken: fine, since every waiter tries again */
    p.listed = true;
    *list = &p;
    atomic_fetch_add_explicit(count, 1, memory_order_seq_cst);
    if (for_room ? aster_chan_send_ready(c) : aster_chan_recv_ready(c)) {
        /* No need to wait. Off the list before the lock goes, so no sender wakes a task that is not parked (which
           would cut its next park short). */
        *list = p.next;
        atomic_fetch_sub(count, 1);
        pthread_mutex_unlock(&c->mu);
        aster_parker_destroy(&p);
        return;
    }
    aster_park(&p, &c->mu, -1);
    aster_spin_lock(&c->mu);
    if (p.listed) { /* only a waker takes it off, but be sure before p goes */
        for (AsterParker** at = list; *at; at = &(*at)->next) {
            if (*at == &p) {
                *at = p.next;
                atomic_fetch_sub(count, 1);
                break;
            }
        }
    }
    pthread_mutex_unlock(&c->mu);
    aster_parker_destroy(&p);
}

/* Milliseconds on a clock that only goes forward. */
static inline int64_t aster_now_ms(void) {
    struct timespec ts;
    clock_gettime(CLOCK_MONOTONIC, &ts);
    return (int64_t)ts.tv_sec * 1000 + ts.tv_nsec / 1000000;
}

/* A different number on every call, for which select case goes first. Defined once in runtime/task.c. */
uint64_t aster_select_seed(void);

/* Sleeps until one of the n_recv channels has a value/ended, or one of the n_send channels has room/ended,
   or until deadline (aster_now_ms; -1 for none). Returns with the waiter taken off every list. */
static inline void aster_select_wait(void* const* recv_chans, size_t n_recv, void* const* send_chans, size_t n_send,
                                     int64_t deadline) {
    AsterParker w;
    aster_parker_init(&w);
    size_t total = n_recv + n_send;
    AsterSelNode* nodes =
        (AsterSelNode*)aster_alloc(aster_array_size(total ? total : 1, sizeof(AsterSelNode), __FILE__, __LINE__));
    size_t reg_recv = 0;
    size_t reg_send = 0;
    bool ready = false;
    for (; reg_recv < n_recv; reg_recv++) {
        AsterChanBlock* c = (AsterChanBlock*)recv_chans[reg_recv];
        aster_spin_lock(&c->mu);
        nodes[reg_recv].w = &w;
        nodes[reg_recv].next = c->selects;
        c->selects = &nodes[reg_recv];
        atomic_fetch_add_explicit(&c->recv_waiting, 1, memory_order_seq_cst);
        pthread_mutex_unlock(&c->mu);
        if (aster_chan_recv_ready(c)) {
            reg_recv++;
            ready = true;
            break;
        }
    }
    if (!ready) {
        for (; reg_send < n_send; reg_send++) {
            AsterChanBlock* c = (AsterChanBlock*)send_chans[reg_send];
            AsterSelNode* node = &nodes[n_recv + reg_send];
            aster_spin_lock(&c->mu);
            node->w = &w;
            node->next = c->send_selects;
            c->send_selects = node;
            atomic_fetch_add_explicit(&c->send_waiting, 1, memory_order_seq_cst);
            pthread_mutex_unlock(&c->mu);
            if (aster_chan_send_ready(c)) {
                reg_send++;
                ready = true;
                break;
            }
        }
    }
    if (!ready) {
        aster_park(&w, NULL, deadline);
    }
    for (size_t i = 0; i < reg_recv; i++) {
        AsterChanBlock* c = (AsterChanBlock*)recv_chans[i];
        aster_spin_lock(&c->mu);
        for (AsterSelNode** p = &c->selects; *p; p = &(*p)->next) {
            if (*p == &nodes[i]) {
                *p = nodes[i].next;
                atomic_fetch_sub(&c->recv_waiting, 1);
                break;
            }
        }
        pthread_mutex_unlock(&c->mu);
    }
    for (size_t i = 0; i < reg_send; i++) {
        AsterChanBlock* c = (AsterChanBlock*)send_chans[i];
        AsterSelNode* node = &nodes[n_recv + i];
        aster_spin_lock(&c->mu);
        for (AsterSelNode** p = &c->send_selects; *p; p = &(*p)->next) {
            if (*p == node) {
                *p = node->next;
                atomic_fetch_sub(&c->send_waiting, 1);
                break;
            }
        }
        pthread_mutex_unlock(&c->mu);
    }
    if (ready && atomic_load(&w.woken)) {
        aster_park(&w, NULL, -1);
    }
    free(nodes);
    aster_parker_destroy(&w);
}

static inline void aster_chan_retain_block(void* raw) {
    AsterChanBlock* c = (AsterChanBlock*)raw;
    atomic_fetch_add_explicit(&c->refs, 1, memory_order_relaxed);
}

static inline void aster_chan_release_block(void* raw) {
    AsterChanBlock* c = (AsterChanBlock*)raw;
    if (atomic_fetch_sub_explicit(&c->refs, 1, memory_order_acq_rel) == 1) {
        pthread_mutex_destroy(&c->mu);
        free((void*)c->stamps);
        free(c);
    }
}

static inline void aster_chan_free(void* raw) {
    aster_chan_release_block(raw);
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

static inline void aster_io_flush(void) {
    fflush(stdout);
    fflush(stderr);
}

/* The next byte of standard input, or -1 at its end. */
static inline int32_t aster_io_read_byte(void) {
    int c = getchar();
    return c == EOF ? -1 : (int32_t)c;
}

// --- std/string ---

/* A substring s[lo..hi], panicking if out of range. Returns a NUL-terminated str. */
static inline AsterStr aster_str_slice(AsterStr s, size_t lo, size_t hi, const char* file, int line) {
    if (lo > hi || hi > s.len) {
        char msg[128];
        snprintf(msg, sizeof msg, "string slice bounds %zu..%zu out of range for length %zu", lo, hi, s.len);
        aster_panic(msg, file, line);
    }
    if (lo == hi) {
        return aster_str_lit("", 0);
    }
    if (lo == 0 && hi == s.len) {
        return aster_str_retain(s);
    }
    return aster_str_from_bytes((const uint8_t*)s.ptr + lo, hi - lo);
}

/* Parses a decimal floating-point number without leading/trailing whitespace. Returns true on success. */
static inline bool aster_parse_f64(AsterStr s, double* out) {
    if (s.len == 0 || memchr(s.ptr, '\0', s.len) != NULL) {
        return false;
    }
    unsigned char first = (unsigned char)s.ptr[0];
    if (first == ' ' || first == '\t' || first == '\n' || first == '\r' || first == '\v' || first == '\f') {
        return false;
    }
    /* Reject hex floats (0x...) and nan/inf spellings; require a digit or leading sign + digit/dot. */
    size_t i = (first == '+' || first == '-') ? 1 : 0;
    if (i >= s.len) {
        return false;
    }
    unsigned char c = (unsigned char)s.ptr[i];
    if (!((c >= '0' && c <= '9') || c == '.')) {
        return false;
    }
    if (c == '0' && i + 1 < s.len && (s.ptr[i + 1] == 'x' || s.ptr[i + 1] == 'X')) {
        return false;
    }
    char stack_buf[128];
    char* heap = NULL;
    char* buf = stack_buf;
    if (s.len >= sizeof stack_buf) {
        heap = (char*)aster_alloc(s.len + 1);
        buf = heap;
    }
    memcpy(buf, s.ptr, s.len);
    buf[s.len] = '\0';
    char* end = NULL;
    double v = strtod(buf, &end);
    bool ok = (end == buf + s.len) && (v == v) && (v != (1.0 / 0.0)) && (v != -(1.0 / 0.0));
    free(heap);
    if (ok) {
        *out = v;
    }
    return ok;
}

static inline void aster_str_copy(uint8_t* dst, AsterStr s) {
    if (s.len > 0) {
        memcpy(dst, s.ptr, s.len);
    }
}

/* Writes a number to dst, which has room for ASTER_FLOAT_BUF bytes, and returns its length. */
static inline size_t aster_float_to_text(uint8_t* dst, double v, bool single) {
    aster_format_float((char*)dst, v, single);
    return strlen((char*)dst);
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
