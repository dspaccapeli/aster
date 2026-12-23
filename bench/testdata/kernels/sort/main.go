package main

import "fmt"

type ordered[T any] interface{ Less(T) bool }

type long int64

func (a long) Less(b long) bool { return a < b }

type short int32

func (a short) Less(b short) bool { return a < b }

type item struct{ key, id int64 }

func (a item) Less(b item) bool { return a.key < b.key }

func quick[T ordered[T]](v []T, lo, hi int) {
	if hi-lo < 2 {
		return
	}
	mid := lo + (hi-lo)/2
	v[lo], v[mid] = v[mid], v[lo]
	at := lo
	for i := lo + 1; i < hi; i++ {
		if v[i].Less(v[lo]) {
			at++
			v[at], v[i] = v[i], v[at]
		}
	}
	v[lo], v[at] = v[at], v[lo]
	quick(v, lo, at)
	quick(v, at+1, hi)
}

func main() {
	const n = 1000000
	var longs []long
	var ints []short
	var items []item
	x := int64(12345)
	for i := 0; i < n; i++ {
		x = (x*1103515245 + 12345) % 2147483648
		longs = append(longs, long(x))
		ints = append(ints, short(x))
		items = append(items, item{x, int64(i)})
	}
	quick(longs, 0, n)
	quick(ints, 0, n)
	quick(items, 0, n)
	total := int64(0)
	for i := 0; i < n; i++ {
		total = (total*31 + int64(longs[i]) + int64(ints[i]) + items[i].key) % 1000000007
	}
	fmt.Println(total)
}
