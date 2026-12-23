package main

import (
	"fmt"
	"os"

	"github.com/dexnore/bago/pkg/bakego"
	"github.com/moby/buildkit/client/llb"
)

// Equivalent Go bake definition for TecharoHQ/site docker-bake.hcl.
// Demonstrates:
//   - Variable-driven registry, image name, and tag
//   - Production target pushing straight to a registry (output type=registry,push=true)
//   - Development target inheriting prod config with local Docker daemon load
func main() {
	if err := Configure(bakego.Active()); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func Configure(c *bakego.Context) error {
	registry := c.SetVar("REGISTRY", "ghcr.io")
	imageName := c.SetVar("IMAGE_NAME", "techarohq/site")
	tag := c.SetVar("TAG", "latest")

	www := c.Target("www").
		WithDescription("Production site image pushed to registry").
		WithDockerfile("Dockerfile").
		WithContext(bakego.LocalContext(".")).
		WithTag(
			fmt.Sprintf("%s/%s:%s", registry, imageName, tag),
			fmt.Sprintf("%s/%s:latest", registry, imageName),
		).
		WithPlatform(llb.LinuxAmd64).
		WithOutput(bakego.OutputImage(true, nil))

	c.Target("www-dev").
		WithDescription("Development site image loaded into local Docker").
		Inherit(www).
		WithTag(fmt.Sprintf("%s/%s:dev", registry, imageName)).
		WithOutput(bakego.OutputDocker())

	c.Default(www)
	return nil
}
