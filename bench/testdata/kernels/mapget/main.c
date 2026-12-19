/* The same table as std/map, specialised to i64 keys and values: open addressing with linear probing over slots that
   pack a 16-bit hash tag and an entry index, entries and their hashes kept in insertion order. */
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>

#define INDEX_MASK 0x0000FFFFFFFFFFFFULL
#define TAG_MASK 0xFFFF000000000000ULL

typedef struct { int64_t key, value; } Entry;
typedef struct { Entry* entries; uint64_t* hashes; uint64_t* slots; size_t len, cap, nslots; } Map;

static uint64_t hash(int64_t v) {
    uint64_t x = (uint64_t)v ^ 0x9E3779B97F4A7C15ULL;
    x ^= x >> 30; x *= 0xbf58476d1ce4e5b9ULL;
    x ^= x >> 27; x *= 0x94d049bb133111ebULL;
    return x ^ (x >> 31);
}

static void place(Map* m, size_t p, uint64_t h) {
    size_t mask = m->nslots - 1, i = h & mask;
    while (m->slots[i]) i = (i + 1) & mask;
    m->slots[i] = (h & TAG_MASK) | ((p + 1) & INDEX_MASK);
}

static void grow(Map* m) {
    size_t n = 8;
    while (n < m->len * 2) n *= 2;
    free(m->slots);
    m->slots = calloc(n, sizeof *m->slots);
    m->nslots = n;
    for (size_t p = 0; p < m->len; p++) place(m, p, m->hashes[p]);
}

static long find(const Map* m, int64_t k, uint64_t h) {
    if (!m->len) return -1;
    size_t mask = m->nslots - 1, i = h & mask;
    for (;;) {
        uint64_t slot = m->slots[i];
        if (!slot) return -1;
        if ((slot & TAG_MASK) == (h & TAG_MASK)) {
            size_t p = (slot & INDEX_MASK) - 1;
            if (m->hashes[p] == h && m->entries[p].key == k) return (long)p;
        }
        i = (i + 1) & mask;
    }
}

static void insert(Map* m, int64_t k, int64_t v) {
    uint64_t h = hash(k);
    long p = find(m, k, h);
    if (p >= 0) { m->entries[p].value = v; return; }
    if (m->len == m->cap) {
        m->cap = m->cap ? m->cap * 2 : 4;
        m->entries = realloc(m->entries, m->cap * sizeof *m->entries);
        m->hashes = realloc(m->hashes, m->cap * sizeof *m->hashes);
    }
    m->hashes[m->len] = h;
    m->entries[m->len] = (Entry){ k, v };
    m->len++;
    if (m->len * 2 > m->nslots) grow(m); else place(m, m->len - 1, h);
}

int main(void) {
    Map m = { 0 };
    for (int64_t k = 0; k < 1000000; k++) insert(&m, k * 7, k);
    int64_t s = 0, x = 1;
    for (int64_t i = 0; i < 20000000; i++) {
        x = (x * 1103515245 + 12345) % 2147483648LL;
        int64_t q = (x % 2000000) * 7 / 2 * 2;
        long p = find(&m, q, hash(q));
        if (p >= 0) s += m.entries[p].value;
    }
    printf("%lld\n", (long long)s);
    return 0;
}
