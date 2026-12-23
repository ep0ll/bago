# `bago` Go Bake Examples

Each directory contains a standalone `docker-bake.go` written against `github.com/dexnore/bago/pkg/bakego` (and `llb` / `containerd/platforms` where needed). Most are direct Go translations of real-world `docker-bake.hcl` files from GitHub.

| Example | Source Inspiration | Highlights |
| --- | --- | --- |
| [`multi-target`](./multi-target/docker-bake.go) | Built-in `bago` example | Pointer inheritance, direct LLB `codegen`, `StageRef` selection, multiple outputs, `Matrix` |
| [`docker-buildx`](./docker-buildx/docker-bake.go) | `docker/buildx/docker-bake.hcl` | 17-platform cross-compilation, conditional multi-platform `lint`, `no-cache-filter`, proxy args, `validate` group |
| [`ftpgrab-release`](./ftpgrab-release/docker-bake.go) | `crazy-max/ftpgrab/docker-bake.hcl` | Go CLI release pipeline (`binary`, `artifact`, `artifact-all`, `release`), named local context, `validate` group |
| [`buildkit-bench`](./buildkit-bench/docker-bake.go) | `moby/buildkit-bench/docker-bake.hcl` | Dynamic Git ref & PR URL parsing in pure Go, `GitContext`, `DockerfileInline` aggregators, registry + inline cache |
| [`ci-attestations`](./ci-attestations/docker-bake.go) | `kdpkke/castor-android/docker-bake.hcl` | Minimal CI config with `docker-metadata-action`, `linux/amd64` + `linux/arm64`, SBOM/provenance, GHA cache |
| [`registry-and-dev`](./registry-and-dev/docker-bake.go) | `TecharoHQ/site/docker-bake.hcl` | Prod registry push (`OutputImage(true, nil)`) vs. dev Docker load (`OutputDocker()`) |
| [`monorepo-matrix`](./monorepo-matrix/docker-bake.go) | Multi-service monorepo pattern | `{service, env}` matrix, secrets, SSH, policy config, resource limits, shared LLB metadata, nested groups |

## Inspecting any example

```bash
# List targets and groups
bago -f examples/docker-buildx/docker-bake.go --list=targets

# Print resolved JSON bake plan without building
bago -f examples/buildkit-bench/docker-bake.go --print \
  --var BUILDKIT_REFS=master,pr-1234

# Inspect a specific group
bago -f examples/monorepo-matrix/docker-bake.go --print prod
```
