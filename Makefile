.PHONY: build test print list

build:
	go build -o bin/bago ./cmd/bago

test:
	go test -v ./...

print: build
	./bin/bago -f examples/multi-target/docker-bake.go --print

list: build
	./bin/bago -f examples/multi-target/docker-bake.go --list targets
