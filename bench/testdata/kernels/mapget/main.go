package main

import "fmt"

func main() {
	m := make(map[int64]int64)
	for k := int64(0); k < 1000000; k++ {
		m[k*7] = k
	}
	s, x := int64(0), int64(1)
	for i := 0; i < 20000000; i++ {
		x = (x*1103515245 + 12345) % 2147483648
		q := (x % 2000000) * 7 / 2 * 2
		if v, ok := m[q]; ok {
			s += v
		}
	}
	fmt.Println(s)
}
