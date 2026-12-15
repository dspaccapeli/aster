#include "std_once.h"

const TI ti_u64 = { sizeof(uint64_t), _Alignof(uint64_t), NULL, NULL };
const TI ti_usize = { sizeof(size_t), _Alignof(size_t), NULL, NULL };

// ---- std/vec, compiled once ----

Vec vec_new(void) { return (Vec){ .ptr = NULL, .count = 0, .cap = 0 }; }
size_t vec_len(const Vec* self) { return self->count; }
bool vec_is_empty(const Vec* self) { return self->count == 0; }

void vec_reserve(const TI* T, Vec* self, size_t extra) {
    size_t need = self->count + extra;
    if (need < extra) aster_panic("Vec is too large", __FILE__, 52);
    if (need <= self->cap) return;
    size_t cap = self->cap * 2;
    if (cap < need) cap = need;
    if (cap < 4 && extra == 1) cap = 4;
    self->ptr = aster_realloc(self->ptr, aster_array_size(cap, T->size, __FILE__, 64));
    self->cap = cap;
}

void vec_push(const TI* T, Vec* self, const void* x) {
    if (self->count == self->cap) vec_reserve(T, self, 1);
    memcpy((char*)self->ptr + self->count * T->size, x, T->size);
    self->count += 1;
}

void* vec_borrow(const TI* T, const Vec* self, size_t i, const char* file, int line) {
    if (i >= self->count) aster_panic("index out of bounds", file, line);
    return (char*)self->ptr + i * T->size;
}

void vec_truncate(const TI* T, Vec* self, size_t n) {
    while (self->count > n) {
        self->count -= 1;
        if (T->drop) T->drop(T, (char*)self->ptr + self->count * T->size);
    }
}

void vec_clear(const TI* T, Vec* self) { vec_truncate(T, self, 0); }

void vec_drop(const TI* T, Vec* self) {
    vec_truncate(T, self, 0);
    free(self->ptr);
}

// ---- std/map, compiled once ----

static size_t align_up(size_t n, size_t a) { return (n + a - 1) & ~(a - 1); }

static void entry_drop(const TI* self, void* p) {
    const Layout* l = self->layout;
    for (size_t i = 0; i < l->n; i++) {
        if (l->args[i]->drop) l->args[i]->drop(l->args[i], (char*)p + l->off[i]);
    }
}

// The descriptor of Entry<K, V>, computed on the stack from K's and V's, by C's layout rules.
static void entry_ti(TI* out, Layout* l, const TI* K, const TI* V) {
    size_t al = K->align > V->align ? K->align : V->align;
    l->n = 2;
    l->off[0] = 0;
    l->off[1] = align_up(K->size, V->align);
    l->args[0] = K;
    l->args[1] = V;
    out->size = align_up(l->off[1] + V->size, al);
    out->align = al;
    out->drop = (K->drop || V->drop) ? entry_drop : NULL;
    out->layout = l;
}

typedef struct { uint8_t tag; size_t some; } Option_usize;

Map map_new(void) { return (Map){ .entries = vec_new(), .hashes = vec_new(), .slots = vec_new() }; }

static size_t map_home(const Map* self, uint64_t h) { return (size_t)h & (vec_len(&self->slots) - 1); }

static void map_place(Map* self, size_t p) {
    size_t mask = vec_len(&self->slots) - 1;
    size_t i = map_home(self, *(uint64_t*)vec_borrow(&ti_u64, &self->hashes, p, __FILE__, 65));
    while (*(size_t*)vec_borrow(&ti_usize, &self->slots, i, __FILE__, 66) != 0) i = (i + 1) & mask;
    *(size_t*)vec_borrow(&ti_usize, &self->slots, i, __FILE__, 69) = p + 1;
}

static void map_grow(Map* self) {
    size_t n = 8;
    while (n < vec_len(&self->entries) * 2) n *= 2;
    vec_clear(&ti_usize, &self->slots);
    vec_reserve(&ti_usize, &self->slots, n);
    for (size_t i = 0; i < n; i++) { size_t z = 0; vec_push(&ti_usize, &self->slots, &z); }
    for (size_t p = 0, e = vec_len(&self->entries); p < e; p++) map_place(self, p);
}

static Option_usize map_find(const TI* K, const TI* V, const W_Eq* K_Eq, const W_Hash* K_Hash, const Map* self, const void* k) {
    TI E; Layout EL; entry_ti(&E, &EL, K, V);
    if (vec_is_empty(&self->entries)) return (Option_usize){ .tag = 1 };
    uint64_t h = K_Hash->hash(K, k);
    size_t mask = vec_len(&self->slots) - 1;
    size_t i = map_home(self, h);
    while (*(size_t*)vec_borrow(&ti_usize, &self->slots, i, __FILE__, 123) != 0) {
        size_t p = *(size_t*)vec_borrow(&ti_usize, &self->slots, i, __FILE__, 124) - 1;
        if (*(uint64_t*)vec_borrow(&ti_u64, &self->hashes, p, __FILE__, 125) == h &&
            K_Eq->eq(K, (char*)vec_borrow(&E, &self->entries, p, __FILE__, 125) + EL.off[0], k)) {
            return (Option_usize){ .tag = 0, .some = p };
        }
        i = (i + 1) & mask;
    }
    return (Option_usize){ .tag = 1 };
}

bool map_contains(const TI* K, const TI* V, const W_Eq* K_Eq, const W_Hash* K_Hash, const Map* self, const void* k) {
    return map_find(K, V, K_Eq, K_Hash, self, k).tag == 0;
}

// k and v are moved in: the caller gives up its copies.
void map_insert(const TI* K, const TI* V, const W_Eq* K_Eq, const W_Hash* K_Hash, Map* self, const void* k, const void* v) {
    TI E; Layout EL; entry_ti(&E, &EL, K, V);
    Option_usize f = map_find(K, V, K_Eq, K_Hash, self, k);
    if (f.tag == 0) {
        void* place = (char*)vec_borrow(&E, &self->entries, f.some, __FILE__, 144) + EL.off[1];
        if (V->drop) V->drop(V, place);
        memcpy(place, v, V->size);
        if (K->drop) K->drop(K, (void*)k);
        return;
    }
    uint64_t h = K_Hash->hash(K, k);
    vec_push(&ti_u64, &self->hashes, &h);
    uint8_t entry[E.size];  // the Entry literal, built in place
    memcpy(entry + EL.off[0], k, K->size);
    memcpy(entry + EL.off[1], v, V->size);
    vec_push(&E, &self->entries, entry);
    if (vec_len(&self->entries) * 2 > vec_len(&self->slots)) map_grow(self);
    else map_place(self, vec_len(&self->entries) - 1);
}

void* map_borrow(const TI* K, const TI* V, const W_Eq* K_Eq, const W_Hash* K_Hash, const Map* self, const void* k, const char* file, int line) {
    TI E; Layout EL; entry_ti(&E, &EL, K, V);
    Option_usize f = map_find(K, V, K_Eq, K_Hash, self, k);
    if (f.tag == 0) return (char*)vec_borrow(&E, &self->entries, f.some, __FILE__, 181) + EL.off[1];
    aster_panic("key not found", file, line);
    return NULL;
}

void map_drop(const TI* K, const TI* V, Map* self) {
    TI E; Layout EL; entry_ti(&E, &EL, K, V);
    vec_drop(&E, &self->entries);
    vec_drop(&ti_u64, &self->hashes);
    vec_drop(&ti_usize, &self->slots);
}
