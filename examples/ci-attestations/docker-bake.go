package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/dexnore/bago/pkg/bakego"
	"github.com/moby/buildkit/client/llb"
)

// Equivalent Go bake definition for kdpkke/castor-android docker-bake.hcl.
// Demonstrates:
//   - Minimal GitHub Actions CI build with metadata-action inheritance
//   - Multi-arch linux/amd64 + linux/arm64
//   - SBOM and max-mode provenance attestations
//   - GitHub Actions cache-from / cache-to (mode=max)
func main() {
	if err := Configure(bakego.Active()); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func Configure(c *bakego.Context) error {
	// Filled in by docker/metadata-action in CI; empty for local builds.
	meta := bakego.NewTarget("docker-metadata-action")
	if tags := c.Var("TAGS", ""); tags != "" {
		meta.WithTag(strings.Split(tags, ",")...)
	}

	c.Target("default").
		WithDescription("Multi-arch CI image with SBOM, provenance, and GHA cache").
		Inherit(meta).
		WithContext(bakego.LocalContext(".")).
		WithDockerfile("Dockerfile").
		WithPlatform(llb.LinuxAmd64, llb.LinuxArm64).
		WithAttest(
			bakego.AttestSBOM(""),
			bakego.AttestProvenance("max"),
		).
		WithCacheFrom(bakego.CacheGHA("", "")).
		WithCacheTo(bakego.CacheGHA("", "max"))

	return nil
}
