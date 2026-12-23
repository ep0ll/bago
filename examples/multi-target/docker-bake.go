package main

import (
	"fmt"
	"os"

	"github.com/dexnore/bago/pkg/bakego"
	"github.com/moby/buildkit/client/llb"
)

func main() {
	if err := Configure(bakego.Active()); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

// Configure defines a programmable Go buildx bake graph using:
//   - Pointer-based inheritance (base -> api, web) instead of string names
//   - Direct BuildKit LLB (codegen) linked via typed TargetContext(codegen)
//   - First-class Dockerfile / BuildKit frontend objects & StageRef handles
//   - Multiple BuildKit exports (local directory, OCI tarball, Docker tarball)
//   - Matrix expansion returning real *bakego.Target values
func Configure(c *bakego.Context) error {
	registry := c.SetVar("REGISTRY", "local")
	tag := c.SetVar("TAG", "dev")
	outDir := c.SetVar("OUT_DIR", "./out")

	// Shared base target (never referenced by string name).
	base := bakego.NewTarget("_base").
		WithPlatform(llb.LinuxAmd64, llb.LinuxArm64).
		WithLabel("org.opencontainers.image.version", tag)

	// Pure BuildKit LLB target (no Dockerfile needed).
	codegen := c.Target("codegen").
		WithDescription("Generate shared build metadata using BuildKit LLB").
		WithContext(bakego.LocalContext(".")).
		WithOutput(bakego.OutputLocal(outDir + "/codegen")).
		WithLLB(func(ctx *bakego.Context) (llb.State, error) {
			return llb.Scratch().File(
				llb.Mkdir("/generated", 0o755).
					Mkfile("/generated/build-info.txt", 0o644, []byte("tag="+tag+"\n")),
				llb.WithCustomName("generate build-info.txt"),
			), nil
		})

	// Dockerfile frontend objects.
	apiDF := bakego.Dockerfile("Dockerfile.api",
		bakego.WithFrontendContext(bakego.LocalContext(".")),
		bakego.WithFrontendArg("TAG", tag),
	)
	webDF := bakego.Dockerfile("Dockerfile.web",
		bakego.WithFrontendContext(bakego.LocalContext(".")),
	)

	api := c.Target("api").
		WithDescription("API service image (multiple exports: local + oci tar)").
		Inherit(base).
		FromFrontend(apiDF, "final").
		WithNamedContext("gen", bakego.TargetContext(codegen)).
		WithArg("TAG", tag).
		WithTag(fmt.Sprintf("%s/bago-api:%s", registry, tag)).
		WithOutput(
			bakego.OutputLocal(outDir+"/api"),
			bakego.OutputOCI(outDir+"/api.oci.tar"),
		)

	web := c.Target("web").
		WithDescription("Web frontend image (tar export)").
		Inherit(base).
		FromFrontend(webDF, "").
		WithNamedContext("gen", bakego.TargetContext(codegen)).
		WithTag(fmt.Sprintf("%s/bago-web:%s", registry, tag)).
		WithOutput(bakego.OutputTar(outDir + "/web.tar"))

	// Single-stage target demonstrating direct StageRef selection.
	apiBuilder := c.Target("api-builder").
		WithDescription("API builder stage only").
		Inherit(base).
		InheritStage(apiDF.Stage("builder")).
		WithNamedContext("gen", bakego.TargetContext(codegen)).
		WithArg("TAG", tag).
		WithOutput(bakego.OutputLocal(outDir + "/api-builder"))

	envs := c.Matrix(map[string][]string{
		"env": {"staging", "prod"},
	}, func(combo map[string]string) *bakego.Target {
		env := combo["env"]
		return api.Clone("api-"+env).
			WithArg("ENV", env).
			WithTag(fmt.Sprintf("%s/bago-api:%s-%s", registry, tag, env)).
			WithOutput(bakego.OutputLocal(outDir + "/api-" + env))
	})

	defaultGroup := c.Default(api, web).WithDescription("Core services")
	c.Group("all", codegen, apiBuilder).
		AddGroups(defaultGroup).
		Add(envs...).
		WithDescription("Everything including codegen, builder stage, and matrix variants")

	return nil
}
