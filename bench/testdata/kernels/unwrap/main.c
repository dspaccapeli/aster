#include <stdbool.h>
#include <stdio.h>
#include <stdlib.h>

static bool step(long long x, long long* out) {
    if (x % 1000003 == 0) return false;
    *out = x % 1000;
    return true;
}

int main(void) {
    long long* v = malloc(1000 * sizeof *v);
    for (long long i = 0; i < 1000; i++) v[i] = i * 7;
    long long s = 0, x = 1;
    for (long long r = 0; r < 30000000; r++) {
        x = (x * 1103515245 + 12345) % 2147483648LL;
        long long a;
        s += step(x, &a) ? a : -1;
        long long j = x % 1200;
        s += j < 1000 ? v[j] : 0;
    }
    printf("%lld\n", s);
    free(v);
    return 0;
}
