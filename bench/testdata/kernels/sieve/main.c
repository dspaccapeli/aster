#include <stdbool.h>
#include <stdio.h>
#include <stdlib.h>

int main(void) {
    size_t n = 50000000;
    bool* composite = calloc(n + 1, sizeof(bool));
    long long count = 0;
    for (size_t i = 2; i <= n; i++) {
        if (!composite[i]) {
            count++;
            for (size_t j = i * i; j <= n; j += i) composite[j] = true;
        }
    }
    printf("%lld\n", count);
    free(composite);
    return 0;
}
