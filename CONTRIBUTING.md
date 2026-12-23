# Contributing to bago

Thank you for your interest in contributing to `bago`.

## Prerequisites

- Go (matching the version declared in `go.mod`)
- Git
- Optional: Docker with Buildx / BuildKit for running live frontend integration tests

## Development workflow

1. Fork the repository and create a branch from `main`.
2. Make focused, minimal changes that follow existing Go conventions (`gofmt`, clear error wrapping, and concise comments).
3. Run tests and build locally:

```bash
go test -v ./pkg/bakego/...
go vet ./...
make build
```

4. Keep commits clear and scoped to a single logical change.
5. Open a pull request describing what changed, why, and how you tested it.

## License

By contributing to `bago`, you agree that your contributions will be licensed under the [Apache License 2.0](LICENSE).
