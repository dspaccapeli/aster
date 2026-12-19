#include <stdio.h>
#include <stdlib.h>

int main(void) {
    long long total = 0;
    for (long long round = 0; round < 10; round++) {
        size_t len = 0, cap = 0;
        long long* v = NULL;
        for (long long i = 0; i < 5000000; i++) {
            if (len == cap) {
                cap = cap < 4 ? 4 : cap * 2;
                v = realloc(v, cap * sizeof *v);
            }
            v[len++] = i * 3 + round;
        }
        for (size_t k = 0; k < len; k++) total = (total + v[k]) % 1000000007;
        while (len > 0) total = (total * 7 + v[--len]) % 1000000007;
        free(v);
    }
    printf("%lld\n", total);
    return 0;
}
