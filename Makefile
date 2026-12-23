.PHONY: build test print list

LDFLAGS := -s -w

build:
	go build -trimpath -ldflags="$(LDFLAGS)" -o bin/bago ./cmd/bago

test:
	go test -v ./...

print: build
	./bin/bago -f examples/multi-target/docker-bake.go --print

list: build
	./bin/bago -f examples/multi-target/docker-bake.go --list targets
