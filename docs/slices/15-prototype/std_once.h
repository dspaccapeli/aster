// Prototype of slice 15: what std/vec and std/map would compile to if generic code were compiled once.
#ifndef STD_ONCE_H
#define STD_ONCE_H
#include "runtime.h"

typedef struct TI TI;
typedef struct {
    size_t n;
    size_t off[4];
    const TI* args[4];
} Layout;
struct TI {
    size_t size;
    size_t align;
    void (*drop)(const TI* self, void* value);
    const Layout* layout;
};
typedef struct { bool (*eq)(const TI*, const void*, const void*); } W_Eq;
typedef struct { uint64_t (*hash)(const TI*, const void*); } W_Hash;

// Vec<T> and Map<K, V> have layouts that do not depend on their type arguments.
typedef struct { void* ptr; size_t count; size_t cap; } Vec;
typedef struct { Vec entries; Vec hashes; Vec slots; } Map;

extern const TI ti_u64, ti_usize;

Vec vec_new(void);
size_t vec_len(const Vec* self);
bool vec_is_empty(const Vec* self);
void vec_reserve(const TI* T, Vec* self, size_t extra);
void vec_push(const TI* T, Vec* self, const void* x);
void* vec_borrow(const TI* T, const Vec* self, size_t i, const char* file, int line);
void vec_truncate(const TI* T, Vec* self, size_t n);
void vec_clear(const TI* T, Vec* self);
void vec_drop(const TI* T, Vec* self);

Map map_new(void);
void map_insert(const TI* K, const TI* V, const W_Eq* K_Eq, const W_Hash* K_Hash, Map* self, const void* k, const void* v);
bool map_contains(const TI* K, const TI* V, const W_Eq* K_Eq, const W_Hash* K_Hash, const Map* self, const void* k);
void* map_borrow(const TI* K, const TI* V, const W_Eq* K_Eq, const W_Hash* K_Hash, const Map* self, const void* k, const char* file, int line);
void map_drop(const TI* K, const TI* V, Map* self);
#endif
