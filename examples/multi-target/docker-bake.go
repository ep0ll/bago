package main

import (
	"fmt"

	"github.com/dexnore/bago/pkg/bakego"

	"github.com/dexnore/lumet/instructions"
	"github.com/dexnore/lumet/instructions/from"
	"github.com/moby/buildkit/client/llb"
)

// Configure defines a programmable Go build graph combining:
//   - Pointer-based inheritance (base -> api, web) instead of string names
//   - Lumet instructions (instructions.BuildStage, FromScratch, Env, Label)
//   - Direct BuildKit LLB (codegen) linked via typed TargetContext(codegen)
//   - First-class Dockerfile / BuildKit frontend objects & StageRef handles
//   - Typed Platforms, Outputs, Caches, Secrets, and Group pointers
//   - Matrix expansion returning real *bakego.Target values
func Configure(c *bakego.Context) error {
	registry := c.SetVar("REGISTRY", "local")
	tag := c.SetVar("TAG", "dev")

	// Shared base target (never referenced by string name).
	base := bakego.NewTarget("_base").
		WithPlatform(bakego.PlatformLinuxAMD64, bakego.PlatformLinuxARM64).
		WithLabel("org.opencontainers.image.version", tag).
		WithOutput(bakego.OutputDocker())

	// Lumet instructions target (produces a finalized *instructions.State -> LLB).
	runtimeBase, err := c.BuildStage([]instructions.Instruction{
		instructions.FromScratch(from.Options{As: "runtime-base"}),
		instructions.Env(instructions.Pair("APP_TAG", tag)),
		instructions.Label(instructions.Pair("org.opencontainers.image.title", "bago-example")),
	})
	if err != nil {
		return err
	}

	lumetTarget := c.Target("runtime-base").
		WithDescription("Shared runtime base built via Lumet instructions").
		WithLumet(runtimeBase)

	// Pure BuildKit LLB target (no Dockerfile needed).
	codegen := c.Target("codegen").
		WithDescription("Generate shared build metadata using BuildKit LLB").
		WithLLB(func(ctx *bakego.Context) (llb.State, error) {
			return llb.Scratch().File(
				llb.Mkfile("/generated/build-info.txt", 0o644, []byte("tag="+tag+"\n")),
				llb.WithCustomName("generate build-info.txt"),
			), nil
		})

	// Dockerfile frontend objects whose stages can be inspected via outline or
	// inherited directly via StageRef.
	apiDF := bakego.Dockerfile("Dockerfile.api",
		bakego.WithFrontendContext(bakego.LocalContext(".")),
		bakego.WithFrontendArg("TAG", tag),
	)
	webDF := bakego.Dockerfile("Dockerfile.web",
		bakego.WithFrontendContext(bakego.LocalContext(".")),
	)

	apiBuilder := apiDF.Stage("builder")

	api := c.Target("api").
		WithDescription("API service image").
		Inherit(base).
		InheritStage(apiBuilder).
		WithNamedContext("gen", bakego.TargetContext(codegen)).
		WithNamedContext("runtime-base", bakego.LumetStageContext(runtimeBase)).
		WithArg("TAG", tag).
		WithTag(fmt.Sprintf("%s/bago-api:%s", registry, tag))

	web := c.Target("web").
		WithDescription("Web frontend image").
		Inherit(base).
		FromFrontend(webDF, "").
		WithNamedContext("gen", bakego.TargetContext(codegen)).
		WithTag(fmt.Sprintf("%s/bago-web:%s", registry, tag))

	envs := c.Matrix(map[string][]string{
		"env": {"staging", "prod"},
	}, func(combo map[string]string) *bakego.Target {
		env := combo["env"]
		return api.Clone("api-"+env).
			WithArg("ENV", env).
			WithTag(fmt.Sprintf("%s/bago-api:%s-%s", registry, tag, env))
	})

	defaultGroup := c.Default(api, web).WithDescription("Core services")
	c.Group("all", codegen, lumetTarget).
		AddGroups(defaultGroup).
		Add(envs...).
		WithDescription("Everything including codegen, Lumet stage, and matrix variants")

	return nil
}
