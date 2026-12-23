package main

import (
	"fmt"
	"os"

	"github.com/containerd/platforms"
	"github.com/dexnore/bago/pkg/bakego"
	"github.com/moby/buildkit/client/llb"
)

// Equivalent Go bake definition for crazy-max/ftpgrab docker-bake.hcl.
// Demonstrates:
//   - Go CLI release pipeline (binary, artifact, artifact-all, release)
//   - Named local context ("artifacts") feeding the release target
//   - Docker metadata-action stub inheritance
//   - Validation group (lint, gopls-analyze, vendor-validate)
//   - Conditional multi-platform lint via GOLANGCI_LINT_MULTIPLATFORM
func main() {
	if err := Configure(bakego.Active()); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func parsePlatforms(specs ...string) []llb.ConstraintsOpt {
	out := make([]llb.ConstraintsOpt, 0, len(specs))
	for _, s := range specs {
		out = append(out, llb.Platform(platforms.MustParse(s)))
	}
	return out
}

func Configure(c *bakego.Context) error {
	goVersion := c.Var("GO_VERSION", "")
	destdir := c.SetVar("DESTDIR", "./bin")
	golangciMulti := c.Var("GOLANGCI_LINT_MULTIPLATFORM", "")

	common := bakego.NewTarget("_common").
		WithArg("BUILDKIT_CONTEXT_KEEP_GIT_DIR", "1")
	if goVersion != "" {
		common.WithArg("GO_VERSION", goVersion)
	}

	meta := bakego.NewTarget("docker-metadata-action").
		WithTag("ftpgrab:local")

	mainDF := bakego.Dockerfile("Dockerfile")
	vendorDF := bakego.Dockerfile("./hack/vendor.Dockerfile")
	docsDF := bakego.Dockerfile("./hack/docs.Dockerfile")
	lintDF := bakego.Dockerfile("./hack/lint.Dockerfile")

	c.Target("binary").
		Inherit(common).
		FromFrontend(mainDF, "binary").
		WithOutput(bakego.OutputLocal(destdir + "/build"))

	artifact := c.Target("artifact").
		Inherit(common).
		FromFrontend(mainDF, "artifact").
		WithOutput(bakego.OutputLocal(destdir + "/artifact"))

	c.Target("artifact-all").
		Inherit(artifact).
		WithPlatform(parsePlatforms(
			"darwin/amd64",
			"darwin/arm64",
			"freebsd/amd64",
			"freebsd/arm64",
			"linux/amd64",
			"linux/arm/v6",
			"linux/arm/v7",
			"linux/arm64",
			"linux/ppc64le",
			"linux/riscv64",
			"linux/s390x",
			"windows/amd64",
			"windows/arm64",
		)...)

	c.Target("release").
		FromFrontend(mainDF, "release").
		WithNamedContext("artifacts", bakego.LocalContext(destdir+"/artifact")).
		WithOutput(bakego.OutputLocal(destdir + "/release"))

	image := c.Target("image").
		Inherit(common, meta)

	imageLocal := c.Target("image-local").
		Inherit(image).
		WithOutput(bakego.OutputDocker())

	c.Target("image-all").
		Inherit(image).
		WithPlatform(parsePlatforms(
			"linux/amd64",
			"linux/arm/v6",
			"linux/arm/v7",
			"linux/arm64",
			"linux/ppc64le",
			"linux/riscv64",
			"linux/s390x",
		)...)

	c.Target("test").
		Inherit(common).
		FromFrontend(mainDF, "test-coverage").
		WithOutput(bakego.OutputLocal(destdir + "/coverage"))

	c.Target("vendor").
		Inherit(common).
		FromFrontend(vendorDF, "update").
		WithOutput(bakego.OutputLocal("."))

	c.Target("docs").
		FromFrontend(docsDF, "release").
		WithOutput(bakego.OutputLocal(destdir + "/site"))

	gomodUpdates := c.Target("gomod-updates").
		Inherit(common).
		FromFrontend(vendorDF, "gomod-updates").
		WithOutput(bakego.OutputCacheOnly())
	gomodUpdates.NoCacheFilter = []string{"gomod-updates"}

	lint := c.Target("lint").
		Inherit(common).
		FromFrontend(lintDF, "lint").
		WithOutput(bakego.OutputCacheOnly())
	if golangciMulti != "" {
		lint.WithPlatform(parsePlatforms(
			"darwin/amd64",
			"darwin/arm64",
			"freebsd/amd64",
			"linux/amd64",
			"linux/arm/v6",
			"linux/arm/v7",
			"linux/arm64",
			"linux/ppc64le",
			"linux/riscv64",
			"linux/s390x",
			"windows/amd64",
			"windows/arm64",
		)...)
	}

	goplsAnalyze := c.Target("gopls-analyze").
		Inherit(lint).
		FromFrontend(lintDF, "gopls-analyze")

	vendorValidate := c.Target("vendor-validate").
		Inherit(common).
		FromFrontend(vendorDF, "validate").
		WithOutput(bakego.OutputCacheOnly())

	c.Default(imageLocal).WithDescription("Build local Docker image")
	c.Group("validate", lint, goplsAnalyze, vendorValidate).
		WithDescription("Lint, analyze, and validate vendor directory")

	return nil
}
