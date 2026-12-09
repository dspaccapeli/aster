package main

import "fmt"

func run(iters uint64) uint64 {
	var x, sum uint64 = 1, 0
	for i := uint64(0); i < iters; i++ {
		x = (x*1103515245 + 12345) % 2147483648
		sum += x % 1000
	}
	return sum
}

func main() { fmt.Println(run(400000000)) }
