package main

import (
	"fmt"
	"os"
)

func main() {
	version, _ := os.ReadFile("/VERSION")
	fmt.Printf("worker service version=%s", string(version))
}
