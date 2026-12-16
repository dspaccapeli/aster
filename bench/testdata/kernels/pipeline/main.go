package main

import (
	"fmt"
	"sync"
)

func main() {
	jobs := make(chan int64, 256)
	results := make(chan int64, 256)
	var wg sync.WaitGroup
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := range jobs {
				results <- (n * n) % 1000003
			}
		}()
	}
	go func() {
		for i := 0; i < 2000000; i++ {
			jobs <- int64(i)
		}
		close(jobs)
	}()
	go func() { wg.Wait(); close(results) }()
	total, count := int64(0), int64(0)
	for r := range results {
		total += r
		count++
	}
	fmt.Println(count)
	fmt.Println(total)
}
