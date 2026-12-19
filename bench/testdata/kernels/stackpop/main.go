package main

import "fmt"

func main() {
	total := int64(0)
	for round := int64(0); round < 10; round++ {
		var v []int64
		for i := int64(0); i < 5000000; i++ {
			v = append(v, i*3+round)
		}
		for _, x := range v {
			total = (total + x) % 1000000007
		}
		for len(v) > 0 {
			x := v[len(v)-1]
			v = v[:len(v)-1]
			total = (total*7 + x) % 1000000007
		}
	}
	fmt.Println(total)
}
