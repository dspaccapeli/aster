#include <stdio.h>
#include <stdint.h>
static uint64_t run(uint64_t iters) {
    uint64_t x = 1, sum = 0;
    for (uint64_t i = 0; i < iters; i++) {
        x = (x * 1103515245ULL + 12345ULL) % 2147483648ULL;
        sum += x % 1000;
    }
    return sum;
}
int main(void) { printf("%llu\n", (unsigned long long)run(400000000ULL)); return 0; }
