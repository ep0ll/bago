# bago

[![License](https://img.shields.io/badge/license-Apache%202.0-blue.svg?style=flat-square)](LICENSE)

`bago` is a programmable `docker buildx bake` written in Go on top of
[Buildx](https://github.com/docker/buildx) and
[BuildKit](https://github.com/moby/buildkit) LLB.

Instead of string-heavy HCL definitions, targets, groups, contexts, frontends,
and stage inheritance are expressed as typed Go structs and pointers.

> [!TIP]
> **Key features**
> - Pointer-based target inheritance and nested groups (`Inherits []*Target`, `Group.Targets []*Target`, `Group.Groups []*Group`)
> - Typed build options (`ContextSource`, `Platform`, `Output`, `Cache`, `Secret`, `SSH`, `Attest`, `Policy`, `Resources`)
> - First-class BuildKit frontend & stage inheritance (`Frontend`, `StageRef`, `BuildKitStageResolver`) via gateway subrequests (`frontend.outline`, `frontend.targets`, and target stage `llb.State`)
> - Direct BuildKit LLB target definitions (`WithLLB`, `WithState`)
> - Matrix expansion returning real `*bakego.Target` slices (`Context.Matrix`)
> - Reuses `docker/buildx` bake types, CLI override semantics, and `build.Options` conversion

___

- [Installing](#installing)
- [Building](#building)
- [Getting started](#getting-started)
  - [Defining a Go bake graph](#defining-a-go-bake-graph)
  - [Frontend & stage inheritance](#frontend--stage-inheritance)
  - [Repository layout](#repository-layout)
- [Roadmap](#roadmap)
- [Contributing](#contributing)
- [Security](#security)
- [License](#license)

## Installing

Using `bago` requires:

- Go (matching the version in `go.mod`)
- Docker with [Buildx](https://github.com/docker/buildx) / BuildKit when executing builds or resolving live frontend stages

> [!NOTE]
> `bago` is currently in early development and is installed from source.

```console
$ go mod tidy
$ make build
```

## Building

```console
$ make build
$ ls -lh bin/bago
```

`make build` compiles a stripped binary at `bin/bago` using `-trimpath -ldflags="-s -w"`.

To run the unit tests and checks:

```console
$ go vet ./...
$ go test -v ./pkg/bakego/...
```

## Getting started

### Defining a Go bake graph

Instead of referencing targets, groups, or contexts by string names, `bago`
wires real Go values together. See
[`examples/multi-target/docker-bake.go`](examples/multi-target/docker-bake.go)
for a complete example combining:

- Pointer-based inheritance (`base` inherited by `api` and `web`)
- Direct BuildKit LLB (`codegen` target via `WithLLB`) linked using `TargetContext(codegen)`
- First-class Dockerfile frontend objects (`bakego.Dockerfile("Dockerfile.api", ...)`) and `StageRef` handles (`apiDF.Stage("builder")`)
- Typed BuildKit LLB platforms (`llb.LinuxAmd64`, `llb.LinuxArm64`, `llb.Platform(...)`), outputs (`OutputDocker()`), and nested groups (`c.Default(...)`, `c.Group(...)`)
- Matrix expansion (`c.Matrix(...)`) returning real `*bakego.Target` values

### Frontend & stage inheritance

`bago` treats every BuildKit frontend uniformly through the `StageResolver`
interface (`BuildKitStageResolver` for live BuildKit gateway subrequests):

- `frontend.outline` — inspect a stage's outline (args, secrets, SSH, etc.)
- `frontend.targets` — discover available targets in a frontend definition
- Stage `llb.State` — inherit a stage or mount it as a named context via `StageContext(*StageRef)`

This works with `Dockerfile` today and lets other BuildKit frontends (such as a
future Lumet frontend) plug in the exact same way.

### Repository layout

| Path | Description |
| --- | --- |
| `cmd/bago/` | CLI entry point |
| `pkg/bakego/types.go` | Programmable Go object model (`Context`, `Target`, `Group`, typed options) |
| `pkg/bakego/frontend.go` | `Frontend`, `StageRef`, `Outline`, `FrontendTarget`, and `StageResolver` |
| `pkg/bakego/buildkit_resolver.go` | Live `BuildKitStageResolver` backed by `moby/buildkit/client` gateway subrequests |
| `pkg/bakego/resolve.go` | Inheritance flattening, cycle detection, CLI overrides, `ToBuildOpts`, and JSON output |
| `pkg/bakego/config_test.go` | Unit tests for inheritance, `StageRef` resolution, groups, and matrix expansion |
| `examples/multi-target/` | Multi-target example combining `Dockerfile.api`, `Dockerfile.web`, BuildKit LLB, `StageRef`, and `Matrix` |

## Roadmap

- Expose the full `docker buildx bake` CLI flag surface (`-f`, `--set`, `--var`, `--load`, `--push`, `--print`, `--list`, `--allow`, `--policy`, `--sbom`, `--provenance`, `--call`, `--check`, `--metadata-file`).
- Support additional BuildKit gateway frontends (such as Lumet) alongside `Dockerfile`.
- Add live BuildKit integration tests.

## Contributing

Want to contribute to `bago`? Awesome! You can find information about
contributing to this project in [CONTRIBUTING.md](CONTRIBUTING.md) and our
[Code of Conduct](CODE_OF_CONDUCT.md).

## Security

Please report security vulnerabilities as described in [SECURITY.md](SECURITY.md).

## License

Apache License 2.0 — see [LICENSE](LICENSE).
