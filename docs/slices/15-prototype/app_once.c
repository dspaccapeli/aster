// The benchmark program's package, as slice 15 would compile it: concrete code with static descriptors
// and witnesses, calling std/vec and std/map compiled once.
#include "std_once.h"
#include "std_string.h"
#include "std_io.h"

static void str_drop(const TI* t, void* p) { (void)t; aster_str_drop((AsterStr*)p); }
static const TI ti_i32 = { sizeof(int32_t), _Alignof(int32_t), NULL, NULL };
static const TI ti_i64 = { sizeof(int64_t), _Alignof(int64_t), NULL, NULL };
static const TI ti_str = { sizeof(AsterStr), _Alignof(AsterStr), str_drop, NULL };

static bool i32_eq(const TI* t, const void* a, const void* b) { (void)t; return *(const int32_t*)a == *(const int32_t*)b; }
static uint64_t i32_hash(const TI* t, const void* a) { (void)t; return aster_hash_u64((uint64_t)*(const int32_t*)a); }
static bool str_eq(const TI* t, const void* a, const void* b) { (void)t; return aster_str_eq(*(const AsterStr*)a, *(const AsterStr*)b); }
static uint64_t str_hash(const TI* t, const void* a) { (void)t; const AsterStr* s = a; return aster_hash_bytes(s->ptr, s->len); }
static const W_Eq w_i32_Eq = { i32_eq };
static const W_Hash w_i32_Hash = { i32_hash };
static const W_Eq w_str_Eq = { str_eq };
static const W_Hash w_str_Hash = { str_hash };

static AsterStr key(int64_t i) {
    aster_std_string_T_Builder b = aster_std_string_M_Builder_new();
    aster_std_string_M_Builder_push(&b, aster_str_lit("k", 1));
    aster_std_string_M_Builder_push_i64(&b, i);
    AsterStr r = aster_std_string_M_Builder_to_str(&b);
    aster_std_string_drop_Builder(&b);
    return r;
}

static int64_t vec_i32(int32_t n) {
    Vec v = vec_new();
    for (int32_t i = 0; i < n; i++) vec_push(&ti_i32, &v, &i);
    int64_t s = 0;
    for (int32_t r = 0; r < 10; r++)
        for (size_t i = 0, e = vec_len(&v); i < e; i++) s += (int64_t)*(int32_t*)vec_borrow(&ti_i32, &v, i, __FILE__, 17);
    vec_drop(&ti_i32, &v);
    return s;
}

static int64_t map_i32(int32_t n) {
    Map m = map_new();
    for (int32_t i = 0; i < n; i++) map_insert(&ti_i32, &ti_i32, &w_i32_Eq, &w_i32_Hash, &m, &i, &i);
    int64_t s = 0;
    for (int32_t r = 0; r < 5; r++)
        for (int32_t i = 0; i < n; i++) s += (int64_t)*(int32_t*)map_borrow(&ti_i32, &ti_i32, &w_i32_Eq, &w_i32_Hash, &m, &i, __FILE__, 25);
    map_drop(&ti_i32, &ti_i32, &m);
    return s;
}

static int64_t map_str(const Vec* keys) {
    Map m = map_new();
    for (size_t i = 0, e = vec_len(keys); i < e; i++) {
        AsterStr k = aster_str_retain(*(AsterStr*)vec_borrow(&ti_str, keys, i, __FILE__, 31));
        int64_t v = (int64_t)i;
        map_insert(&ti_str, &ti_i64, &w_str_Eq, &w_str_Hash, &m, &k, &v);
    }
    int64_t s = 0;
    for (int32_t r = 0; r < 5; r++)
        for (size_t i = 0, e = vec_len(keys); i < e; i++)
            s += *(int64_t*)map_borrow(&ti_str, &ti_i64, &w_str_Eq, &w_str_Hash, &m, vec_borrow(&ti_str, keys, i, __FILE__, 33), __FILE__, 33);
    map_drop(&ti_str, &ti_i64, &m);
    return s;
}

uint64_t aster_hash_seed;
int main(int argc, char** argv) {
    aster_hash_init();
    const char* w = argc > 1 ? argv[1] : "";
    Vec keys = vec_new();
    for (int32_t i = 0; i < 1000000; i++) { AsterStr k = key(i); vec_push(&ti_str, &keys, &k); }
    if (!strcmp(w, "vec")) aster_std_io_println_i64(vec_i32(10000000));
    if (!strcmp(w, "mapi")) aster_std_io_println_i64(map_i32(1000000));
    if (!strcmp(w, "maps")) aster_std_io_println_i64(map_str(&keys));
    vec_drop(&ti_str, &keys);
    return 0;
}
