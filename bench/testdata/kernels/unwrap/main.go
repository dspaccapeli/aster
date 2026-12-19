package main

import (
	"errors"
	"fmt"
)

var errBad = errors.New("bad")

func step(x int64) (int64, error) {
	if x%1000003 == 0 {
		return 0, errBad
	}
	return x % 1000, nil
}

func main() {
	v := make([]int64, 0, 1000)
	for i := int64(0); i < 1000; i++ {
		v = append(v, i*7)
	}
	s, x := int64(0), int64(1)
	for r := 0; r < 30000000; r++ {
		x = (x*1103515245 + 12345) % 2147483648
		if a, err := step(x); err == nil {
			s += a
		} else {
			s += -1
		}
		if j := x % 1200; j < int64(len(v)) {
			s += v[j]
		}
	}
	fmt.Println(s)
}
