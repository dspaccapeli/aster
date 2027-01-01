#ifndef ASTER_RUNTIME_H
#define ASTER_RUNTIME_H

/* Version of the C extension ABI exposed to external companion .c packages (AsterStr, AsterOwnedClosure,
   aster_type_keep, AsterParkerOps / aster_parker_*). Bump on any incompatible change. */
#define ASTER_RUNTIME_ABI 2

/* POSIX and BSD interfaces (clock_gettime, getaddrinfo, MAP_ANONYMOUS, ...), which glibc hides under a strict
   -std=c11. Every generated file and every C file of the runtime includes this header before any other. */
#ifndef _DEFAULT_SOURCE
#define _DEFAULT_SOURCE 1
#endif

#include <float.h>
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

/* Longer text made while the program runs lives in a block that counts the str values pointing at it, and is
   freed when the count reaches zero. Text never changes, so a block can be shared, also between threads.
   The text is followed by a zero byte, for C functions. */
typedef struct {
    _Atomic size_t count;
    char bytes[];
} AsterTextBlock;

/* A str. Text of up to ASTER_STR_SHORT bytes that is made while the program runs is kept in the str itself, so it needs
   no block, and a copy no count: it is in _text, followed by zeros. Other text is pointed at, and the top bit of _len says
   so. It has no block if it is a literal or a constant. The length is in the rest of _len either way, so that a loop over
   the text needs no more checks for there being two forms. A str that is all zeros is "". */
typedef union {
    struct {
        const char* _ptr;
        AsterTextBlock* _block;
        uint64_t _len;
    };
    char _text[16];
    uint64_t _word[3];
} AsterStr;

#define ASTER_STR_SHORT 15
#define ASTER_STR_LONG ((uint64_t)1 << 63)
/* The length of a str that need not be in a variable, for generated code: a dev build does not inline functions. */
#define ASTER_STR_LEN(s) ((size_t)((s)._len & ~ASTER_STR_LONG))

static inline bool aster_str_is_long(const AsterStr* s) {
    return (s->_len & ASTER_STR_LONG) != 0;
}

/* The text of a str, for the C code of packages: its length in bytes, and the bytes, which may include zeros. The pointer
   is never NULL. It may lead into the variable that s points at, so it is good for as long as that keeps its value and
   its place. Packages use these, and aster_cstr for a C string, instead of the fields above: what an AsterStr holds can
   change without a new ABI version. */
static inline size_t aster_str_len(const AsterStr* s) {
    return ASTER_STR_LEN(*s);
}

static inline const char* aster_str_ptr(const AsterStr* s) {
    return aster_str_is_long(s) ? s->_ptr : s->_text;
}

/* A non-escaping closure: `fn` is the lifted body and `env` points at the creator's stack frame. Every closure is called
   as void fn(void* env, void* out_ret, void* param...), with a pointer to each argument and to storage for the result
   (NULL is allowed for unit). See SPEC §3.5. */
typedef struct {
    void (*fn)(void);
    void* env;
} AsterClosure;

/* A callable value (`fn`, `inout fn` or `sink fn`), which owns its captures: `env` is a heap block holding them, or
   NULL if there are none, and `drop_env` drops them and frees it. The body of a sink fn takes the captures but leaves
   `env`: whoever calls one then calls aster_owned_fn_called, which passes `called` as true, so that only `env` is freed.
   An fn or inout fn keeps its captures when it is called, so its `drop_env` ignores `called` and drops them. The first
   two fields match AsterClosure, so the others can be lent. */
typedef struct {
    void (*fn)(void);
    void* env;
    void (*drop_env)(void*, bool called);
} AsterOwnedClosure;

/* Ends a sink fn that has been called. Its caller does this right after the call. */
static inline void aster_owned_fn_called(AsterOwnedClosure* c) {
    if (c->drop_env) {
        c->drop_env(c->env, true);
    }
}

/* Any function, and how to define the body of a generic function, so that each version of it gets its own: see
   internal/codegen/pertype.go. gcc is only asked to inline it, since it gives an error where it cannot, as for a body
   that a closure passed to it calls again. */
typedef void (*AsterFn)(void);
#ifdef __clang__
#define ASTER_BODY inline __attribute__((always_inline))
#else
#define ASTER_BODY inline
#endif

#if defined(__GNUC__) || defined(__clang__)
#define ASTER_UNUSED __attribute__((unused))
#else
#define ASTER_UNUSED
#endif

/* Storage for a value of size bytes, aligned for any type: see opaqueStorage in internal/codegen/instance.go. */
#define ASTER_SMALL 64
#define ASTER_STORAGE(name, size) \
    _Alignas(max_align_t) uint8_t _small_##name[ASTER_SMALL]; \
    _Alignas(max_align_t) uint8_t _large_##name[(size) <= ASTER_SMALL ? 1 : (size)]; \
    uint8_t* name = (size) <= ASTER_SMALL ? _small_##name : _large_##name

/* A value of type unit, wherever one is stored. C's void is only the return type of a function that returns nothing,
   what Ptr<unit> points at, and what generic code calls a type it does not know. */
typedef uint8_t AsterUnit;

/* Slice<T> as seen by generic code: the same {pointer, length} layout as every Slice<X>, with an
   untyped element pointer. Elements are reached through the element's AsterTypeInfo size. */
#ifndef aster_Slice_void_DEFINED
#define aster_Slice_void_DEFINED
typedef struct {
    void* ptr;
    size_t len;
} aster_Slice_void;
#endif

/* A str that points at len bytes which nothing counts, such as those of a literal. */
static inline AsterStr aster_str_lit(const char* ptr, size_t len) {
    AsterStr s = { ._word = { 0 } };
    if (len > 0) {
        s._ptr = ptr;
        s._len = len | ASTER_STR_LONG;
    }
    return s;
}

/* What a panic in this header calls it. __FILE__ would say where the runtime was when the object was compiled. */
#define ASTER_RUNTIME_FILE "runtime/runtime.h"

/* Ends the program after the message of a panic at line of file. */
#ifdef ASTER_TRACE
/* A dev build prints the calls that led there. Its main function says first which compiler finds them, and where the
   project is. */
_Noreturn void aster_abort(const char* file, int line);
void aster_trace_with(const char* aster, const char* root);
#else
#define aster_abort(file, line) abort()
#endif

/* The main function of a test program calls this, so that `aster test` learns why a test failed (core.c). */
void aster_test_report_start(void);

_Noreturn void aster_panic(const char* msg, const char* file, int line);
_Noreturn void aster_index_panic(size_t idx, size_t len, const char* file, int line);
_Noreturn void aster_slice_panic(size_t lo, size_t hi, size_t len, const char* file, int line);

/* Returns idx once checked, so generated code evaluates an index expression exactly once. */
static inline size_t aster_bounds_check(size_t idx, size_t len, const char* file, int line) {
    if (idx >= len) {
        aster_index_panic(idx, len, file, line);
    }
    return idx;
}

/* s[i], checked. It calls nothing, since a dev build would not inline that. */
static inline uint8_t aster_str_at(const AsterStr* s, size_t i, const char* file, int line) {
    if (i >= ASTER_STR_LEN(*s)) {
        aster_bounds_check(i, ASTER_STR_LEN(*s), file, line);
    }
    return (uint8_t)(s->_len & ASTER_STR_LONG ? s->_ptr : s->_text)[i];
}

_Noreturn void aster_panic_str(AsterStr msg, const char* file, int line);

/* panic(msg) at line in_line of a function that was called from line, or from C if file is NULL. */
_Noreturn void aster_panic_in(AsterStr msg, const char* file, int line, const char* in_file, int in_line);

/* todo(msg) at line: code that is still to be written. msg is empty if there is none. */
_Noreturn void aster_todo(AsterStr msg, const char* file, int line);

/* Checks slice sub-range lo..hi against len, returning hi - lo. */
static inline size_t aster_slice_range_check(size_t lo, size_t hi, size_t len, const char* file, int line) {
    if (lo > hi || hi > len) {
        aster_slice_panic(lo, hi, len, file, line);
    }
    return hi - lo;
}

/* Addition, subtraction and multiplication, which panic if the result does not fit. They are C99 inline functions with
   their one compiled copy in core.c: optimized code inlines them, and a dev build calls that copy, which is optimized.
   Inlining them at -O0 too made objects 2.3 times as big, and programs slower than the calls do. */
_Noreturn void aster_overflow(const char* op, const char* file, int line);
#define ASTER_OVERFLOWS_add(T, a, b, r) __builtin_expect(__builtin_add_overflow((T)(a), (T)(b), r), 0)
#define ASTER_OVERFLOWS_sub(T, a, b, r) __builtin_expect(__builtin_sub_overflow((T)(a), (T)(b), r), 0)
#define ASTER_OVERFLOWS_mul(T, a, b, r) __builtin_expect(__builtin_mul_overflow((T)(a), (T)(b), r), 0)
#define ASTER_CHECKED_OP(T, name, op, word) \
    inline T aster_##op##_##name(T a, T b, const char* file, int line) { \
        T r; \
        if (ASTER_OVERFLOWS_##op(T, a, b, &r)) aster_overflow(word, file, line); \
        return r; \
    }
#define ASTER_CHECKED_OPS(T, name) \
    ASTER_CHECKED_OP(T, name, add, "addition") \
    ASTER_CHECKED_OP(T, name, sub, "subtraction") \
    ASTER_CHECKED_OP(T, name, mul, "multiplication")
ASTER_CHECKED_OPS(int8_t, i8)
ASTER_CHECKED_OPS(int16_t, i16)
ASTER_CHECKED_OPS(int32_t, i32)
ASTER_CHECKED_OPS(int64_t, i64)
ASTER_CHECKED_OPS(ptrdiff_t, isize)
ASTER_CHECKED_OPS(uint8_t, u8)
ASTER_CHECKED_OPS(uint16_t, u16)
ASTER_CHECKED_OPS(uint32_t, u32)
ASTER_CHECKED_OPS(uint64_t, u64)
ASTER_CHECKED_OPS(size_t, usize)

/* Integer division. C leaves x / 0 and MIN / -1 undefined: the first panics, and so does the second, whose result does
   not fit. Its remainder is 0. */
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
#define ASTER_DIV_SIGNED(T, MIN, name) \
    ASTER_DIV_COMMON(T, name, if (b == -1 && a == MIN) aster_overflow("division", file, line);, if (b == -1) return 0;)
#define ASTER_DIV_UNSIGNED(T, name) ASTER_DIV_COMMON(T, name, , )
ASTER_DIV_SIGNED(int8_t, INT8_MIN, i8)
ASTER_DIV_SIGNED(int16_t, INT16_MIN, i16)
ASTER_DIV_SIGNED(int32_t, INT32_MIN, i32)
ASTER_DIV_SIGNED(int64_t, INT64_MIN, i64)
ASTER_DIV_SIGNED(ptrdiff_t, PTRDIFF_MIN, isize)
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

static inline uint64_t aster_str_hash(AsterStr s) {
    return aster_hash_bytes(aster_str_ptr(&s), aster_str_len(&s));
}

static inline bool aster_str_eq(AsterStr a, AsterStr b) {
    if (!aster_str_is_long(&a) && !aster_str_is_long(&b)) {
        return ((a._word[0] ^ b._word[0]) | (a._word[1] ^ b._word[1]) | (a._word[2] ^ b._word[2])) == 0;
    }
    size_t n = aster_str_len(&a);
    return n == aster_str_len(&b) && memcmp(aster_str_ptr(&a), aster_str_ptr(&b), n) == 0;
}

/* Writes the shortest decimal that reads back as the same number. */
#define ASTER_FLOAT_BUF 48
static inline void aster_format_float(char* buf, double v, bool single) {
    if (v != v || v - v != 0) {
        strcpy(buf, v != v ? "nan" : v < 0 ? "-inf" : "inf");
        return;
    }
    if (v > -1e15 && v < 1e15 && v == (double)(int64_t)v && (v != 0 || 1 / v > 0)) { /* and not -0 */
        snprintf(buf, ASTER_FLOAT_BUF, "%lld", (long long)v);
        return;
    }
    /* Reading any decimal of so many digits as a number and writing that with as many gives the decimal again. So if a shorter
       one reads back as v, then this one is the same with zeros after it, and there is no need to try them all. Only the
       numbers closest to 0 have less precision. */
    int sure = single ? FLT_DIG : DBL_DIG, most = single ? FLT_DECIMAL_DIG : DBL_DECIMAL_DIG;
    double tiny = single ? FLT_MIN : DBL_MIN;
    int digits = v > -tiny && v < tiny ? 1 : sure;
    for (;; digits++) {
        snprintf(buf, ASTER_FLOAT_BUF, "%.*e", digits - 1, v);
        if (digits == most || (single ? strtof(buf, NULL) == (float)v : strtod(buf, NULL) == v)) break;
    }
    char* e = strchr(buf, 'e');
    int exp = atoi(e + 1);
    char* end = e; /* of the digits, without the zeros */
    while (digits > 1 && end[-1] == '0') {
        end--;
        digits--;
    }
    if (digits == 1 && end[-1] == '.') {
        end--;
    }
    if (exp < -5 || exp >= 21) { /* keep the exponent */
        memmove(end, e, strlen(e) + 1);
        return;
    }
    int decimals = digits - 1 - exp;
    snprintf(buf, ASTER_FLOAT_BUF, "%.*f", decimals > 0 ? decimals : 0, v);
}

static inline void* aster_alloc(size_t size) {
    void* p = malloc(size == 0 ? 1 : size);
    if (!p) {
        aster_panic("out of memory", ASTER_RUNTIME_FILE, __LINE__);
    }
    return p;
}

static inline void* aster_realloc(void* ptr, size_t size) {
    void* p = realloc(ptr, size == 0 ? 1 : size);
    if (!p) {
        aster_panic("out of memory", ASTER_RUNTIME_FILE, __LINE__);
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

/* The block that s counts in, or NULL. */
static inline AsterTextBlock* aster_str_block(const AsterStr* s) {
    return aster_str_is_long(s) ? s->_block : NULL;
}

/* A copy of a str: the same text, counted once more if it is in a block. */
static inline AsterStr aster_str_retain(AsterStr s) {
    AsterTextBlock* b = aster_str_block(&s);
    if (b) {
        atomic_fetch_add_explicit(&b->count, 1, memory_order_relaxed);
    }
    return s;
}

static inline void aster_str_drop(AsterStr* s) {
    AsterTextBlock* b = aster_str_block(s);
    if (b && atomic_fetch_sub_explicit(&b->count, 1, memory_order_acq_rel) == 1) {
        free(b);
    }
}

/* Copies up to 16 bytes with overlapping loads/stores so short copies avoid a memcpy call. */
static inline void aster_copy_short(char* dst, const char* src, size_t len) {
    if (len >= 8) {
        uint64_t a, b;
        memcpy(&a, src, 8);
        memcpy(&b, src + len - 8, 8);
        memcpy(dst, &a, 8);
        memcpy(dst + len - 8, &b, 8);
    } else if (len >= 4) {
        uint32_t a, b;
        memcpy(&a, src, 4);
        memcpy(&b, src + len - 4, 4);
        memcpy(dst, &a, 4);
        memcpy(dst + len - 4, &b, 4);
    } else if (len > 0) {
        char a = src[0], b = src[len / 2], c = src[len - 1];
        dst[0] = a;
        dst[len / 2] = b;
        dst[len - 1] = c;
    }
}

/* A str that holds the len bytes at src itself: at most ASTER_STR_SHORT. */
static inline AsterStr aster_str_short(const char* src, size_t len) {
    AsterStr s = { ._word = { 0 } };
    aster_copy_short(s._text, src, len);
    s._len = len;
    return s;
}

/* The str for the first len bytes of block b, which becomes its own, or is freed if they fit in the str. */
static inline AsterStr aster_str_from_block(AsterTextBlock* b, size_t len) {
    if (len <= ASTER_STR_SHORT) {
        AsterStr s = aster_str_short(b->bytes, len);
        free(b);
        return s;
    }
    atomic_init(&b->count, 1);
    b->bytes[len] = 0;
    AsterStr s;
    s._ptr = b->bytes;
    s._block = b;
    s._len = len | ASTER_STR_LONG;
    return s;
}

/* New text: a copy of the len bytes at src. */
static inline AsterStr aster_str_from_bytes(const uint8_t* src, size_t len) {
    if (len <= ASTER_STR_SHORT) {
        return aster_str_short((const char*)src, len);
    }
    if (len > PTRDIFF_MAX - sizeof(AsterTextBlock) - 1) {
        aster_panic("allocation too large", ASTER_RUNTIME_FILE, __LINE__);
    }
    AsterTextBlock* b = (AsterTextBlock*)aster_alloc(sizeof(AsterTextBlock) + len + 1);
    memcpy(b->bytes, src, len);
    return aster_str_from_block(b, len);
}

/* A substring s[lo..hi], panicking if out of range. Returns a NUL-terminated str. */
static inline AsterStr aster_str_slice(AsterStr s, size_t lo, size_t hi, const char* file, int line) {
    size_t len = aster_str_len(&s);
    if (lo > hi || hi > len) {
        char msg[128];
        snprintf(msg, sizeof msg, "string slice bounds %zu..%zu out of range for length %zu", lo, hi, len);
        aster_panic(msg, file, line);
    }
    if (lo == 0 && hi == len) {
        return aster_str_retain(s);
    }
    return aster_str_from_bytes((const uint8_t*)aster_str_ptr(&s) + lo, hi - lo);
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
   type arguments (struct) or the payloads, NULL for a variant without one, and then for an enum with a Drop of its own
   the type arguments. Generic code builds these on its stack, so what outlives the call needs aster_type_keep. */
struct AsterLayout {
    size_t n;
    const size_t* off;
    const AsterTypeInfo* const* args;
    size_t n_off, n_args;
    bool kept; /* made by aster_type_keep */
};

/* The first member of every witness table. NULL for a constant one; a table that generic code builds on its stack is
   followed by the n_ctx descriptors and tables its methods need, and kinds says which each is ('t' or 'w'). */
typedef struct {
    size_t n_ctx;
    const char* kinds;
    size_t ctx_at, size; /* where they start, and the size of it all */
} AsterWitnessCtx;

/* These primitives have canonical Display text. Their descriptors have one address across packages. */
extern const AsterTypeInfo aster_ti_str;
extern const AsterTypeInfo aster_ti_bool;
extern const AsterTypeInfo aster_ti_i8;
extern const AsterTypeInfo aster_ti_i16;
extern const AsterTypeInfo aster_ti_i32;
extern const AsterTypeInfo aster_ti_i64;
extern const AsterTypeInfo aster_ti_u8;
extern const AsterTypeInfo aster_ti_u16;
extern const AsterTypeInfo aster_ti_u32;
extern const AsterTypeInfo aster_ti_u64;
extern const AsterTypeInfo aster_ti_isize;
extern const AsterTypeInfo aster_ti_usize;

/* Descriptors of the types whose layout is the same whatever they point at or hold: pointers (and fn values), slices
   and closures. Generic code uses them to lay out a struct with such a field. */
static const AsterTypeInfo aster_ti_ptr = { sizeof(void*), _Alignof(void*), NULL, NULL };
static const AsterTypeInfo aster_ti_slice = { sizeof(aster_Slice_void), _Alignof(aster_Slice_void), NULL, NULL };
/* What a closure that returns nothing gives for a type parameter, as in `m.lock(|c| { c.n += 1 })`: one unused byte. */
static const AsterTypeInfo aster_ti_unit = { sizeof(AsterUnit), _Alignof(AsterUnit), NULL, NULL };
static const AsterTypeInfo aster_ti_closure = { sizeof(AsterClosure), _Alignof(AsterClosure), NULL, NULL };

static inline void aster_owned_fn_drop(AsterOwnedClosure* c) {
    if (c->drop_env) {
        c->drop_env(c->env, false);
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

/* Drops a fixed-size array value known through its descriptor: elements in reverse order. */
static inline void aster_drop_array(const AsterTypeInfo* ti, void* value) {
    const AsterTypeInfo* elem = ti->layout->args[0];
    if (elem && elem->drop) {
        for (size_t i = ti->layout->n; i > 0; i--) {
            elem->drop(elem, (char*)value + (i - 1) * elem->size);
        }
    }
}

static inline void aster_drop_any(const AsterTypeInfo* ti, void* ptr) {
    if (ti && ti->drop) {
        ti->drop(ti, ptr);
    }
}

/* --- Shared fundamentals (runtime/core.c) --- */

/* A descriptor, or a witness table, equal to the one given and valid for good: itself if it is a constant, else a copy.
   Equal ones share a copy, so there are only as many as the program has types. */
const AsterTypeInfo* aster_type_keep(const AsterTypeInfo* ti);
const void* aster_witness_keep(const void* w);


extern int aster_argc;
extern char** aster_argv;

int64_t aster_now_ms(void);
int aster_cpu_count(void);
void aster_cond_init_monotonic(pthread_cond_t* cv);
void aster_cond_timedwait_ms(pthread_cond_t* cv, pthread_mutex_t* mu, int64_t left_ms);

#if defined(__aarch64__)
#define ASTER_CPU_RELAX() __asm__ volatile("yield")
#elif defined(__x86_64__)
#define ASTER_CPU_RELAX() __asm__ volatile("pause")
#else
#define ASTER_CPU_RELAX() ((void)0)
#endif

/* Locks mu, first trying for a short while without sleeping: such a lock is held for a few instructions, and on
   macOS a contended pthread mutex goes to the kernel at once. Go's runtime locks spin the same way. */
static inline void aster_spin_lock(pthread_mutex_t* mu) {
    for (int i = 0; i < 64; i++) {
        if (pthread_mutex_trylock(mu) == 0) {
            return;
        }
        ASTER_CPU_RELAX();
    }
    pthread_mutex_lock(mu);
}

/* The text of the variable s as a C string, good for as long as aster_str_ptr(&s) is, or NULL and EINVAL in errno if it
   holds a zero byte. */
#define aster_cstr(s) aster_cstr_of(&(s))
const char* aster_cstr_of(const AsterStr* s);
uint8_t* aster_cstr_dup(const char* s);
AsterStr aster_cstr_take(uint8_t* p);
int32_t aster_errno_last(void);
void aster_errno_set(int32_t err);
AsterStr aster_errno_text(int32_t code);

/* Waiting: OS-thread condvar default + optional @aster/task M:N scheduler hook.
   Whatever waits (a channel, a Mutex, select, Task.join, net poller) puts a parker on a wait list
   under its lock and parks. A task parks by switching away from its stack; a plain thread by a
   condition variable. Whoever finds a parker on a list, holding that list's lock, may unpark it;
   the first unpark wins. A parker is taken off every list before it goes. */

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

typedef struct {
    AsterTask* (*current_task)(void);
    bool (*park_task)(AsterParker* p, pthread_mutex_t* held, int64_t deadline);
    bool (*unpark_task)(AsterParker* p);
} AsterParkerOps;

void aster_parker_register(const AsterParkerOps* ops);
void aster_parker_init(AsterParker* p);
void aster_parker_destroy(AsterParker* p);
/* Waits until unparked, or until deadline (aster_now_ms; -1 for none), and returns false if the deadline passed.
   held, if not NULL, is unlocked once an unpark can no longer be missed; it is not locked again. */
bool aster_park(AsterParker* p, pthread_mutex_t* held, int64_t deadline);
bool aster_unpark(AsterParker* p);
/* The running task, or else the running thread. */
uintptr_t aster_exec_id(void);
bool aster_in_task(void); /* running as a task that can switch away, not as a thread */

#endif // ASTER_RUNTIME_H
