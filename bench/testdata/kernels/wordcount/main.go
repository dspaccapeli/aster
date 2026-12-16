package main

import (
	"fmt"
	"strconv"
	"strings"
)

func main() {
	counts := map[string]int64{}
	x := int64(12345)
	for i := 0; i < 2000000; i++ {
		x = (x*1103515245 + 12345) % 2147483648
		var b strings.Builder
		b.WriteString("w")
		b.WriteString(strconv.FormatInt(x%100000, 10))
		counts[b.String()]++
	}
	most := int64(0)
	for _, v := range counts {
		if v > most {
			most = v
		}
	}
	fmt.Println(len(counts))
	fmt.Println(most)
}
