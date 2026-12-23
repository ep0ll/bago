package main

import (
	"fmt"
	"os"

	"github.com/dexnore/bago/pkg/bakego"
	"github.com/moby/buildkit/client/llb"
)

// Real-world multi-service monorepo bake definition combining:
//   - Shared BuildKit LLB asset/version generation target
//   - Matrix expansion across {service, env} axes
//   - Build secrets (env + file), SSH forwarding, and BuildKit policy config
//   - Resource limits and entitlements
//   - Nested groups (core, staging, prod, all)
func main() {
	if err := Configure(bakego.Active()); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func Configure(c *bakego.Context) error {
	registry := c.SetVar("REGISTRY", "ghcr.io/acme")
	tag := c.SetVar("TAG", "dev")
	strictPolicy := c.Bool("POLICY_STRICT", false)

	// Shared LLB metadata target linked into every service.
	meta := c.Target("build-meta").
		WithDescription("Generate build metadata file using BuildKit LLB").
		WithOutput(bakego.OutputCacheOnly()).
		WithLLB(func(ctx *bakego.Context) (llb.State, error) {
			return llb.Scratch().File(
				llb.Mkfile("/VERSION", 0o644, []byte(tag+"\n")),
				llb.WithCustomName("write /VERSION"),
			), nil
		})

	base := bakego.NewTarget("_base").
		WithPlatform(llb.LinuxAmd64, llb.LinuxArm64).
		WithLabel("org.opencontainers.image.version", tag).
		WithNamedContext("meta", bakego.TargetContext(meta)).
		WithSecret(
			bakego.SecretEnv("npm_token", "NPM_TOKEN"),
			bakego.SecretFile("netrc", "./secrets/netrc"),
		).
		WithSSH(bakego.SSHDefault()).
		WithPolicy(bakego.Policy{
			Files:  []string{"policy.rego"},
			Strict: &strictPolicy,
		}).
		WithAttest(
			bakego.AttestSBOM(""),
			bakego.AttestProvenance("min"),
		)
	base.Resources = &bakego.Resources{
		Memory:    "4g",
		CPUShares: 1024,
	}

	services := []string{"api", "worker", "web"}
	envs := []string{"staging", "prod"}

	var stagingTargets, prodTargets []*bakego.Target
	allVariants := c.Matrix(map[string][]string{
		"service": services,
		"env":     envs,
	}, func(combo map[string]string) *bakego.Target {
		svc := combo["service"]
		env := combo["env"]

		t := bakego.NewTarget(fmt.Sprintf("%s-%s", svc, env)).
			WithDescription(fmt.Sprintf("%s service (%s)", svc, env)).
			Inherit(base).
			WithContext(bakego.LocalContext("./services/"+svc)).
			WithDockerfile("Dockerfile").
			WithArg("SERVICE", svc).
			WithArg("ENV", env).
			WithTag(fmt.Sprintf("%s/%s:%s-%s", registry, svc, tag, env)).
			WithCacheFrom(bakego.CacheGHA(svc+"-"+env, "")).
			WithCacheTo(bakego.CacheGHA(svc+"-"+env, "max"))

		if env == "prod" {
			t.WithOutput(bakego.OutputImage(true, nil))
			prodTargets = append(prodTargets, t)
		} else {
			t.WithOutput(bakego.OutputDocker())
			stagingTargets = append(stagingTargets, t)
		}
		return t
	})

	stagingGroup := c.Group("staging", stagingTargets...).WithDescription("Local staging images")
	prodGroup := c.Group("prod", prodTargets...).WithDescription("Production images pushed to registry")
	c.Default(stagingTargets...).WithDescription("Default builds staging images locally")
	c.Group("all", meta).Add(allVariants...).AddGroups(stagingGroup, prodGroup).
		WithDescription("Build metadata plus every service/environment variant")

	return nil
}
