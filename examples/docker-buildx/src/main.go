package main

import "fmt"

func version() string {
	return "docker-buildx-example"
}

func main() {
	fmt.Println(version())
}
