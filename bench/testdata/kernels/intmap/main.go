package main

import "fmt"

func main() {
	m := make(map[int64]int64)
	x := int64(12345)
	for i := 0; i < 3000000; i++ {
		x = (x*1103515245 + 12345) % 2147483648
		m[x%1000003]++
	}
	hits := 0
	for i := 0; i < 3000000; i++ {
		x = (x*1103515245 + 12345) % 2147483648
		if _, ok := m[x%2000003]; ok {
			hits++
		}
	}
	fmt.Println(len(m))
	fmt.Println(hits)
}
