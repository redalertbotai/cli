package main

import "fmt"

// greet builds a fixed greeting; it exists only as E2E scan input.
func greet(name string) string {
	return fmt.Sprintf("hello, %s", name)
}

func main() {
	fmt.Println(greet("e2e"))
}
