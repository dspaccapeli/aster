#include <inttypes.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>

typedef struct { int64_t key, id; } Item;

#define QUICK(name, T, KEY)                                                                                             \
    static void name(T* v, size_t lo, size_t hi) {                                                                     \
        if (hi - lo < 2) return;                                                                                       \
        T t = v[lo]; v[lo] = v[lo + (hi - lo) / 2]; v[lo + (hi - lo) / 2] = t;                                          \
        size_t at = lo;                                                                                                \
        for (size_t i = lo + 1; i < hi; i++) {                                                                         \
            if (KEY(v[i]) < KEY(v[lo])) {                                                                              \
                at++;                                                                                                  \
                t = v[at]; v[at] = v[i]; v[i] = t;                                                                     \
            }                                                                                                          \
        }                                                                                                              \
        t = v[lo]; v[lo] = v[at]; v[at] = t;                                                                           \
        name(v, lo, at);                                                                                               \
        name(v, at + 1, hi);                                                                                           \
    }
#define SELF(x) (x)
#define ITEM_KEY(x) ((x).key)
QUICK(quick_i64, int64_t, SELF)
QUICK(quick_i32, int32_t, SELF)
QUICK(quick_item, Item, ITEM_KEY)

int main(void) {
    size_t n = 1000000;
    int64_t* longs = malloc(n * sizeof *longs);
    int32_t* ints = malloc(n * sizeof *ints);
    Item* items = malloc(n * sizeof *items);
    int64_t x = 12345;
    for (size_t i = 0; i < n; i++) {
        x = (x * 1103515245 + 12345) % 2147483648;
        longs[i] = x;
        ints[i] = (int32_t)x;
        items[i] = (Item){ x, (int64_t)i };
    }
    quick_i64(longs, 0, n);
    quick_i32(ints, 0, n);
    quick_item(items, 0, n);
    int64_t total = 0;
    for (size_t i = 0; i < n; i++) total = (total * 31 + longs[i] + ints[i] + items[i].key) % 1000000007;
    printf("%" PRId64 "\n", total);
    free(longs);
    free(ints);
    free(items);
    return 0;
}
