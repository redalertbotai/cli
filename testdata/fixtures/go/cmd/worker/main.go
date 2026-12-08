package main

import (
	"fmt"

	"example.com/fixture/go/internal/service"
	"example.com/fixture/go/internal/store"
	"example.com/fixture/go/internal/util"
)

func main() {
	svc := service.NewHealthService(store.NewStore())
	fmt.Println(util.FormatStatus("worker", svc.Check()))
}
