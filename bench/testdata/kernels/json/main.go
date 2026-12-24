package main

import (
	"encoding/json"
	"fmt"
)

type Item struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Price int32  `json:"price"`
	Live  bool   `json:"live"`
}

type Order struct {
	Number   int64   `json:"number"`
	Customer string  `json:"customer"`
	Note     *string `json:"note"`
	Items    []Item  `json:"items"`
}

func main() {
	order := Order{Customer: "Ada"}
	for i := 0; i < 10; i++ {
		order.Items = append(order.Items, Item{int64(i) * 1000, "a product with a longer name", 1999, i%2 == 0})
	}
	n := 0
	for i := 0; i < 1000000; i++ {
		order.Number = int64(i)
		b, err := json.Marshal(&order)
		if err != nil {
			panic(err)
		}
		n += len(b)
	}
	fmt.Println(n)
}
