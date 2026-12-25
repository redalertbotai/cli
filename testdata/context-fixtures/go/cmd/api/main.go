package main

import (
	"net/http"

	"example.com/shop/internal/handler"
	"example.com/shop/internal/middleware"
)

func main() {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/orders", handler.Orders)
	_ = http.ListenAndServe(":8080", middleware.RequireToken(mux))
}
