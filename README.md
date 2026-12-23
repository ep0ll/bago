# bago

Programmable `docker buildx bake` written in Go (interpreted via Yaegi) using **Buildx**, **Lumet** (`instructions`, `context`), and **BuildKit LLB**.

Module path: `github.com/dexnore/bago`

## Architecture

Instead of mimicking HCL strings, every programmable concept is a real Go type or pointer:

- **Pointer-based inheritance & groups** (`Inherits []*Target`, `Group.Targets []*Target`, `Group.Groups []*Group`)
- **Typed contexts** (`LocalContext`, `GitContext`, `HTTPContext`, `ImageContext`, `TargetContext(*Target)`, `StageContext(*StageRef)`, `LLBContext(llb.State)`, `LumetStageContext(*instructions.State)`)
- **Dockerfile & BuildKit frontend stage inheritance** (`Frontend`, `StageRef`, `StageResolver`, `BuildKitStageResolver` supporting `frontend.outline`, `frontend.targets`, and stage `llb.State` retrieval)
- **Lumet instructions integration** (`t.WithLumet(state)`, `t.WithLumetFunc(fn)`, `t.WithInstructions(instrs, opts...)`, `c.BuildStage(instrs, opts...)`)
- **Direct BuildKit LLB** (`t.WithLLB(fn)`, `t.WithState(st)`)
- **Typed options** (`Platform`, `Output`, `Cache`, `Secret`, `SSH`, `Attest`, `Policy`, `Resources`)

## Layout

- `pkg/bakego/types.go` — Programmable Go object model (`Context`, `Target`, `Group`, `ContextSource`, typed options).
- `pkg/bakego/frontend.go` — `Frontend`, `StageRef`, `Outline`, `FrontendTarget`, and `StageResolver`.
- `pkg/bakego/buildkit_resolver.go` — Live `BuildKitStageResolver` using `moby/buildkit/client` and gateway subrequests (`frontend.outline`, `frontend.targets`, target stage LLB).
- `pkg/bakego/lumet.go` — Lumet `instructions` integration (`WithLumet`, `WithLumetFunc`, `WithInstructions`, `LumetStageContext`, `BuildStage`).
- `pkg/bakego/resolve.go` — Pointer DAG resolution, cycle detection, CLI overrides, conversion to `docker/buildx/bake` & `build.Options`, and JSON rendering.
- `pkg/interp/interp.go` & `pkg/interp/symbols.go` — Embedded Yaegi interpreter runner and exports for `bakego`, `lumet/instructions`, and `buildkit/client/llb`.
- `pkg/bakego/config_test.go` & `pkg/bakego/lumet_test.go` — Unit tests.
- `cmd/bago/main.go` — Cobra CLI mirroring `docker buildx bake` flags (`-f`, `--set`, `--var`, `--policy`, `--allow`, `--builder`, `--progress`, `--sbom`, `--provenance`, `--call`, `--check`, `--load`, `--push`, `--no-cache`, `--pull`, `--print`, `--list`, `--metadata-file`).
- `examples/multi-target/` — Example combining `Dockerfile.api`, `Dockerfile.web`, Lumet `instructions`, BuildKit LLB, `StageRef`, and `Matrix`.

## Verify locally

```bash
cd /Users/sai/vscode/bago
go mod tidy
go test -v ./...
make print
make list
```
