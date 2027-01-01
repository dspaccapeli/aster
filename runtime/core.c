/* Shared runtime fundamentals compiled once per program: monotonic clock, CPU count,
   the copies of descriptors that outlive a call, the OS-thread Parker with a registration hook for @aster/task's M:N scheduler, and
   C-string / errno helpers shared by std/os, std/fs, and @aster/net. */

#include "runtime.h"

#include <errno.h>
#include <fcntl.h>
#include <sys/uio.h>

/* Descriptors used to recognize keys whose Display text preserves equality. */
#define ASTER_TEXT_KEY_TYPE(name, ctype, drop) \
    const AsterTypeInfo aster_ti_##name = { sizeof(ctype), _Alignof(ctype), drop, NULL }

static void drop_str_key(const AsterTypeInfo* ti, void* value) {
    (void)ti;
    aster_str_drop(value);
}

ASTER_TEXT_KEY_TYPE(str, AsterStr, drop_str_key);
ASTER_TEXT_KEY_TYPE(bool, bool, NULL);
ASTER_TEXT_KEY_TYPE(i8, int8_t, NULL);
ASTER_TEXT_KEY_TYPE(i16, int16_t, NULL);
ASTER_TEXT_KEY_TYPE(i32, int32_t, NULL);
ASTER_TEXT_KEY_TYPE(i64, int64_t, NULL);
ASTER_TEXT_KEY_TYPE(u8, uint8_t, NULL);
ASTER_TEXT_KEY_TYPE(u16, uint16_t, NULL);
ASTER_TEXT_KEY_TYPE(u32, uint32_t, NULL);
ASTER_TEXT_KEY_TYPE(u64, uint64_t, NULL);
ASTER_TEXT_KEY_TYPE(isize, ptrdiff_t, NULL);
ASTER_TEXT_KEY_TYPE(usize, size_t, NULL);
#undef ASTER_TEXT_KEY_TYPE

bool aster_display_text_is_key(void* type) {
    return type == &aster_ti_str
        || type == &aster_ti_bool
        || type == &aster_ti_i8
        || type == &aster_ti_i16
        || type == &aster_ti_i32
        || type == &aster_ti_i64
        || type == &aster_ti_u8
        || type == &aster_ti_u16
        || type == &aster_ti_u32
        || type == &aster_ti_u64
        || type == &aster_ti_isize
        || type == &aster_ti_usize;
}

/* --- Test reports ---
   The main function of a test program asks for them. Other programs write none.
   Each record has a kind and two lengths on a line, then two length-prefixed fields.
   Write it in one operation so concurrent threads cannot interleave their records.
   internal/driver/testreport.go reads it. */
static char* test_report; /* the file, or NULL */

void aster_test_report_start(void) {
    const char* path = getenv("ASTER_TEST_REPORT");
    if (!path) return;
    test_report = strdup(path);
    unsetenv("ASTER_TEST_REPORT"); /* a program that the test runs does not report for it */
}

static void write_test_report(const char* kind, size_t a_len, size_t b_len, struct iovec* parts, int count) {
    if (!test_report) return;
    int fd = open(test_report, O_WRONLY | O_CREAT | O_APPEND, 0600);
    if (fd < 0) return;
    char head[64];
    int n = snprintf(head, sizeof head, "%s %zu %zu\n", kind, a_len, b_len);
    if (n > 0 && (size_t)n < sizeof head) {
        parts[0] = (struct iovec){ head, (size_t)n };
        ssize_t written = writev(fd, parts, count);
        (void)written;
    }
    close(fd);
}

void aster_test_report(AsterStr kind, AsterStr a, AsterStr b) {
    struct iovec parts[] = {
        { NULL, 0 },
        { (void*)(uintptr_t)aster_str_ptr(&a), aster_str_len(&a) },
        { (void*)(uintptr_t)aster_str_ptr(&b), aster_str_len(&b) },
    };
    write_test_report(aster_str_ptr(&kind), aster_str_len(&a), aster_str_len(&b), parts, 3);
}

/* --- Panics --- */

static void report_panic(const char* prefix, const char* msg, size_t len, const char* file, int line, const char* in_file, int in_line) {
    /* The second field is file:line, with a NUL and another file:line when there is a caller. */
    char at[32], in[32];
    size_t at_len = (size_t)snprintf(at, sizeof at, ":%d", line);
    size_t in_len = in_file ? (size_t)snprintf(in, sizeof in, ":%d", in_line) : 0;
    size_t file_len = strlen(file);
    size_t in_file_len = in_file ? strlen(in_file) : 0;
    size_t prefix_len = strlen(prefix);
    struct iovec parts[] = {
        { NULL, 0 },
        { (void*)(uintptr_t)prefix, prefix_len },
        { (void*)(uintptr_t)msg, len },
        { (void*)(uintptr_t)file, file_len },
        { at, at_len + (in_file != NULL) },
        { (void*)(uintptr_t)in_file, in_file_len },
        { in, in_len },
    };
    write_test_report("panic", prefix_len + len, file_len + at_len + (in_file != NULL) + in_file_len + in_len, parts, in_file ? 7 : 5);
}

static _Noreturn void panic_message(const char* prefix, const char* msg, size_t len, const char* file, int line, const char* in_file, int in_line) {
    fflush(stdout);
    report_panic(prefix, msg, len, file, line, in_file, in_line);
    if (in_file) {
        fprintf(stderr, "panic at %s:%d: %s%s\n  in %s:%d\n", file, line, prefix, msg, in_file, in_line);
    } else {
        fprintf(stderr, "panic at %s:%d: %s%s\n", file, line, prefix, msg);
    }
    aster_abort(file, line);
}

_Noreturn void aster_panic(const char* msg, const char* file, int line) {
    panic_message("", msg, strlen(msg), file, line, NULL, 0);
}

_Noreturn void aster_panic_str(AsterStr msg, const char* file, int line) {
    panic_message("", aster_str_ptr(&msg), aster_str_len(&msg), file, line, NULL, 0);
}

_Noreturn void aster_panic_in(AsterStr msg, const char* file, int line, const char* in_file, int in_line) {
    if (!file) aster_panic_str(msg, in_file, in_line);
    panic_message("", aster_str_ptr(&msg), aster_str_len(&msg), file, line, in_file, in_line);
}

_Noreturn void aster_index_panic(size_t idx, size_t len, const char* file, int line) {
    char msg[128];
    snprintf(msg, sizeof msg, "index %zu out of bounds (len %zu)", idx, len);
    aster_panic(msg, file, line);
}

_Noreturn void aster_slice_panic(size_t lo, size_t hi, size_t len, const char* file, int line) {
    char msg[128];
    snprintf(msg, sizeof msg, "slice bounds %zu..%zu out of range for length %zu", lo, hi, len);
    aster_panic(msg, file, line);
}

_Noreturn void aster_todo(AsterStr msg, const char* file, int line) {
    size_t len = aster_str_len(&msg);
    panic_message(len ? "not yet implemented: " : "not yet implemented", aster_str_ptr(&msg), len, file, line, NULL, 0);
}

/* --- Integer overflow --- */

_Noreturn void aster_overflow(const char* op, const char* file, int line) {
    char msg[64];
    snprintf(msg, sizeof msg, "integer overflow in %s", op);
    aster_panic(msg, file, line);
}

/* The compiled copies of the checked operators, for code that does not inline them. */
#define ASTER_CHECKED_COPY(T, name) \
    extern inline T aster_add_##name(T a, T b, const char* file, int line); \
    extern inline T aster_sub_##name(T a, T b, const char* file, int line); \
    extern inline T aster_mul_##name(T a, T b, const char* file, int line);
ASTER_CHECKED_COPY(int8_t, i8)
ASTER_CHECKED_COPY(int16_t, i16)
ASTER_CHECKED_COPY(int32_t, i32)
ASTER_CHECKED_COPY(int64_t, i64)
ASTER_CHECKED_COPY(ptrdiff_t, isize)
ASTER_CHECKED_COPY(uint8_t, u8)
ASTER_CHECKED_COPY(uint16_t, u16)
ASTER_CHECKED_COPY(uint32_t, u32)
ASTER_CHECKED_COPY(uint64_t, u64)
ASTER_CHECKED_COPY(size_t, usize)

/* --- Monotonic clock and CPU count --- */

int64_t aster_now_ms(void) {
    struct timespec ts;
    clock_gettime(CLOCK_MONOTONIC, &ts);
    return (int64_t)ts.tv_sec * 1000 + ts.tv_nsec / 1000000;
}

int aster_cpu_count(void) {
    static atomic_int n;
    int v = atomic_load_explicit(&n, memory_order_relaxed);
    if (v == 0) {
        long c = sysconf(_SC_NPROCESSORS_ONLN);
        v = c > 0 ? (int)c : 1;
        atomic_store_explicit(&n, v, memory_order_relaxed);
    }
    return v;
}

/* --- Monotonic condition variable helpers --- */

void aster_cond_init_monotonic(pthread_cond_t* cv) {
#if defined(__linux__)
    pthread_condattr_t attr;
    pthread_condattr_init(&attr);
    pthread_condattr_setclock(&attr, CLOCK_MONOTONIC);
    pthread_cond_init(cv, &attr);
    pthread_condattr_destroy(&attr);
#else
    pthread_cond_init(cv, NULL);
#endif
}

void aster_cond_timedwait_ms(pthread_cond_t* cv, pthread_mutex_t* mu, int64_t left_ms) {
    if (left_ms <= 0) {
        return;
    }
    const int64_t max_wait_ms = INT64_C(365) * 86400 * 1000;
    if (left_ms > max_wait_ms) {
        left_ms = max_wait_ms;
    }
#if defined(__APPLE__)
    struct timespec rel;
    rel.tv_sec = (time_t)(left_ms / 1000);
    rel.tv_nsec = (long)((left_ms % 1000) * 1000000);
    pthread_cond_timedwait_relative_np(cv, mu, &rel);
#else
#if defined(__linux__)
    const clockid_t clock = CLOCK_MONOTONIC; /* as aster_cond_init_monotonic set it */
#else
    const clockid_t clock = CLOCK_REALTIME;
#endif
    struct timespec ts;
    clock_gettime(clock, &ts);
    ts.tv_sec += (time_t)(left_ms / 1000);
    ts.tv_nsec += (long)((left_ms % 1000) * 1000000);
    if (ts.tv_nsec >= 1000000000L) {
        ts.tv_sec++;
        ts.tv_nsec -= 1000000000L;
    }
    pthread_cond_timedwait(cv, mu, &ts);
#endif
}

/* --- Descriptors and witness tables that outlive the call that built them --- */

enum { KEPT_BUCKETS = 256 };

typedef struct KeptType {
    struct KeptType* next;
    AsterTypeInfo ti;
    AsterLayout layout;
} KeptType;

typedef struct KeptWitness {
    struct KeptWitness* next;
    size_t size;
    _Alignas(max_align_t) char table[];
} KeptWitness;

static pthread_mutex_t kept_mu = PTHREAD_MUTEX_INITIALIZER;
static KeptType* kept_types[KEPT_BUCKETS];
static KeptWitness* kept_witnesses[KEPT_BUCKETS];

static size_t kept_bucket(const void* const* words, size_t n, uint64_t h) {
    for (size_t i = 0; i < n; i++) {
        h = aster_hash_fin(h * 31 + (uint64_t)(uintptr_t)words[i]);
    }
    return (size_t)(h % KEPT_BUCKETS);
}

const AsterTypeInfo* aster_type_keep(const AsterTypeInfo* ti) {
    if (!ti || !ti->layout || ti->layout->kept) {
        return ti;
    }
    const AsterLayout* l = ti->layout;
    /* Its parts first, so that equal types have the same args and can be compared by them. */
    const AsterTypeInfo** args = (const AsterTypeInfo**)aster_alloc(l->n_args * sizeof *args);
    for (size_t i = 0; i < l->n_args; i++) {
        args[i] = aster_type_keep(l->args[i]);
    }
    size_t b = kept_bucket((const void* const*)args, l->n_args, (uint64_t)ti->size);
    pthread_mutex_lock(&kept_mu);
    KeptType* k = kept_types[b];
    for (; k; k = k->next) {
        if (k->ti.size == ti->size && k->ti.align == ti->align && k->ti.drop == ti->drop && k->layout.n == l->n &&
            k->layout.n_off == l->n_off && k->layout.n_args == l->n_args &&
            (l->n_off == 0 || memcmp(k->layout.off, l->off, l->n_off * sizeof *l->off) == 0) &&
            (l->n_args == 0 || memcmp(k->layout.args, args, l->n_args * sizeof *args) == 0)) {
            break;
        }
    }
    if (k) {
        aster_free(args);
    } else {
        size_t* off = (size_t*)aster_alloc(l->n_off * sizeof *off);
        for (size_t i = 0; i < l->n_off; i++) {
            off[i] = l->off[i];
        }
        k = (KeptType*)aster_alloc(sizeof *k);
        k->ti = *ti;
        k->layout = *l;
        k->layout.off = off;
        k->layout.args = args;
        k->layout.kept = true;
        k->ti.layout = &k->layout;
        k->next = kept_types[b];
        kept_types[b] = k;
    }
    pthread_mutex_unlock(&kept_mu);
    return &k->ti;
}

const void* aster_witness_keep(const void* w) {
    const AsterWitnessCtx* c = *(const AsterWitnessCtx* const*)w;
    if (!c) {
        return w;
    }
    /* A table is all pointers. The copy's first is NULL: it is as good as a constant. */
    KeptWitness* k = (KeptWitness*)aster_alloc(sizeof *k + c->size);
    k->size = c->size;
    memcpy(k->table, w, c->size);
    const void** words = (const void**)(void*)k->table;
    words[0] = NULL;
    const void** ctx = (const void**)(void*)(k->table + c->ctx_at);
    for (size_t i = 0; i < c->n_ctx; i++) {
        ctx[i] = c->kinds[i] == 't' ? (const void*)aster_type_keep((const AsterTypeInfo*)ctx[i]) : aster_witness_keep(ctx[i]);
    }
    size_t b = kept_bucket(words, c->size / sizeof *words, 0);
    pthread_mutex_lock(&kept_mu);
    KeptWitness* at = kept_witnesses[b];
    while (at && (at->size != k->size || memcmp(at->table, k->table, k->size) != 0)) {
        at = at->next;
    }
    if (at) {
        aster_free(k);
    } else {
        at = k;
        k->next = kept_witnesses[b];
        kept_witnesses[b] = k;
    }
    pthread_mutex_unlock(&kept_mu);
    return at->table;
}

/* --- Parker seam: OS-thread condvar default + @aster/task M:N hook --- */

static _Atomic(const AsterParkerOps*) aster_parker_ops;

void aster_parker_register(const AsterParkerOps* ops) {
    atomic_store_explicit(&aster_parker_ops, ops, memory_order_release);
}

bool aster_in_task(void) {
    const AsterParkerOps* ops = atomic_load_explicit(&aster_parker_ops, memory_order_acquire);
    return ops && ops->current_task() != NULL;
}

uintptr_t aster_exec_id(void) {
    const AsterParkerOps* ops = atomic_load_explicit(&aster_parker_ops, memory_order_acquire);
    AsterTask* t = ops ? ops->current_task() : NULL;
    return t ? (uintptr_t)t : (uintptr_t)pthread_self();
}

void aster_parker_init(AsterParker* p) {
    memset(p, 0, sizeof *p);
    const AsterParkerOps* ops = atomic_load_explicit(&aster_parker_ops, memory_order_acquire);
    p->task = ops ? ops->current_task() : NULL;
    p->id = p->task ? (uintptr_t)p->task : (uintptr_t)pthread_self();
    if (!p->task) {
        pthread_mutex_init(&p->mu, NULL);
        aster_cond_init_monotonic(&p->cv);
    }
}

void aster_parker_destroy(AsterParker* p) {
    if (!p->task) {
        pthread_mutex_destroy(&p->mu);
        pthread_cond_destroy(&p->cv);
    }
}

bool aster_unpark(AsterParker* p) {
    if (!p->task) {
        pthread_mutex_lock(&p->mu);
        bool did = atomic_load(&p->woken) == 0;
        if (did) {
            atomic_store(&p->woken, 1);
            pthread_cond_signal(&p->cv);
        }
        pthread_mutex_unlock(&p->mu);
        return did;
    }
    const AsterParkerOps* ops = atomic_load_explicit(&aster_parker_ops, memory_order_acquire);
    return ops->unpark_task(p);
}

bool aster_park(AsterParker* p, pthread_mutex_t* held, int64_t deadline) {
    if (!p->task) {
        pthread_mutex_lock(&p->mu);
        if (held) {
            pthread_mutex_unlock(held);
        }
        bool woken = true;
        while (atomic_load(&p->woken) == 0) {
            if (deadline < 0) {
                pthread_cond_wait(&p->cv, &p->mu);
                continue;
            }
            int64_t left = deadline - aster_now_ms();
            if (left <= 0) {
                atomic_store(&p->woken, 1); /* nobody else can wake it now */
                woken = false;
                break;
            }
            aster_cond_timedwait_ms(&p->cv, &p->mu, left);
        }
        pthread_mutex_unlock(&p->mu);
        return woken;
    }
    const AsterParkerOps* ops = atomic_load_explicit(&aster_parker_ops, memory_order_acquire);
    return ops->park_task(p, held, deadline);
}

/* --- C-string and errno helpers shared by std/os, std/fs, @aster/net --- */

static _Thread_local int32_t tls_aster_errno;

const char* aster_cstr_of(const AsterStr* s) {
    const char* p = aster_str_ptr(s);
    if (memchr(p, '\0', aster_str_len(s)) != NULL) {
        errno = EINVAL;
        return NULL;
    }
    return p;
}

uint8_t* aster_cstr_dup(const char* s) {
    size_t n = strlen(s);
    uint8_t* p = (uint8_t*)aster_alloc(n + 1);
    memcpy(p, s, n + 1);
    return p;
}

AsterStr aster_cstr_take(uint8_t* p) {
    if (!p) {
        return aster_str_lit("", 0);
    }
    AsterStr s = aster_str_from_bytes(p, strlen((const char*)p));
    free(p);
    return s;
}

int32_t aster_errno_last(void) {
    return tls_aster_errno;
}

void aster_errno_set(int32_t err) {
    tls_aster_errno = err;
}

AsterStr aster_errno_text(int32_t code) {
    char buf[256];
    buf[0] = '\0';
#if defined(__GLIBC__) && defined(_GNU_SOURCE)
    const char* m = strerror_r(code, buf, sizeof buf);
    return aster_str_from_bytes((const uint8_t*)m, strlen(m));
#else
    if (strerror_r(code, buf, sizeof buf) != 0) {
        snprintf(buf, sizeof buf, "error %d", (int)code);
    }
    return aster_str_from_bytes((const uint8_t*)buf, strlen(buf));
#endif
}
