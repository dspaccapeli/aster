package main

import "fmt"

func main() {
	n := 50000000
	composite := make([]bool, 0, n+1)
	for i := 0; i <= n; i++ {
		composite = append(composite, false)
	}
	count := int64(0)
	for i := 2; i <= n; i++ {
		if !composite[i] {
			count++
			for j := i * i; j <= n; j += i {
				composite[j] = true
			}
		}
	}
	fmt.Println(count)
}
