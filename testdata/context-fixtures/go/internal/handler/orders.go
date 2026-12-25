package handler

import "net/http"

// Orders answers the orders listing route.
func Orders(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
}
