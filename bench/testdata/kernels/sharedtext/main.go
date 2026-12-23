package main

import "fmt"

type row struct {
	name string
	n    int64
}

func work(s string) int64 {
	r := row{s, 0}
	for i := 0; i < 2000000; i++ {
		r = row{s, r.n + 1}
	}
	return r.n + int64(len(r.name))
}

func main() {
	text := fmt.Sprint("text made at run time ", 12345)
	sums := make(chan int64)
	for t := 0; t < 4; t++ {
		go func() { sums <- work(text) }()
	}
	total := int64(0)
	for t := 0; t < 4; t++ {
		total += <-sums
	}
	fmt.Println(total)
}
