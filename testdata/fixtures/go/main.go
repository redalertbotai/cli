package main

import (
	"fmt"
	"net/http"

	"example.com/fixture/go/internal/handler"
)

func main() {
	http.HandleFunc("/health", handler.Health)
	fmt.Println("listening on :8080")
	_ = http.ListenAndServe(":8080", nil)
}
