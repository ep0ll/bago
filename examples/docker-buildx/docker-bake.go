package main

import (
	"fmt"
	"os"

	"github.com/containerd/platforms"
	"github.com/dexnore/bago/pkg/bakego"
	"github.com/moby/buildkit/client/llb"
)

// Equivalent Go bake definition for upstream docker/buildx docker-bake.hcl.
// Demonstrates:
//   - Shared base & metadata helper target inheritance
//   - Conditional multi-platform linting (GOLANGCI_LINT_MULTIPLATFORM)
//   - 17-platform cross-compilation using containerd/platforms + llb.Platform
//   - no-cache-filter targets (mod-outdated, govulncheck)
//   - Multiple Dockerfile frontends (lint, vendor, docs, authors, govulncheck)
//   - Proxy and coverage conditional args for integration-test-base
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
	docsFormats := c.SetVar("DOCS_FORMATS", "md")
	destdir := c.SetVar("DESTDIR", "./bin")
	testCoverage := c.Var("TEST_COVERAGE", "")
	golangciMulti := c.Var("GOLANGCI_LINT_MULTIPLATFORM", "")
	httpProxy := c.SetVar("HTTP_PROXY", "")
	httpsProxy := c.SetVar("HTTPS_PROXY", "")
	noProxy := c.SetVar("NO_PROXY", "")
	testBuildkitTag := c.Var("TEST_BUILDKIT_TAG", "")
	govulncheckFormat := c.Var("GOVULNCHECK_FORMAT", "")

	crossPlatforms := parsePlatforms(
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
		"netbsd/amd64",
		"netbsd/arm64",
		"openbsd/amd64",
		"openbsd/arm64",
		"windows/amd64",
		"windows/arm64",
	)

	lintPlatforms := parsePlatforms(
		"darwin/amd64",
		"darwin/arm64",
		"freebsd/amd64",
		"freebsd/arm64",
		"linux/amd64",
		"linux/arm64",
		"linux/s390x",
		"linux/ppc64le",
		"linux/riscv64",
		"netbsd/amd64",
		"netbsd/arm64",
		"openbsd/amd64",
		"openbsd/arm64",
		"windows/amd64",
		"windows/arm64",
	)

	metaHelper := bakego.NewTarget("meta-helper").
		WithTag("docker/buildx-bin:local")

	common := bakego.NewTarget("_common").
		WithArg("BUILDKIT_CONTEXT_KEEP_GIT_DIR", "1")
	if goVersion != "" {
		common.WithArg("GO_VERSION", goVersion)
	}

	lintDF := bakego.Dockerfile("./hack/dockerfiles/lint.Dockerfile")
	vendorDF := bakego.Dockerfile("./hack/dockerfiles/vendor.Dockerfile")
	docsDF := bakego.Dockerfile("./hack/dockerfiles/docs.Dockerfile")
	authorsDF := bakego.Dockerfile("./hack/dockerfiles/authors.Dockerfile")
	govulnDF := bakego.Dockerfile("./hack/dockerfiles/govulncheck.Dockerfile")
	mainDF := bakego.Dockerfile("Dockerfile")

	lint := c.Target("lint").
		Inherit(common).
		FromFrontend(lintDF, "").
		WithArg("GOLANGCI_FROM_SOURCE", "true").
		WithOutput(bakego.OutputCacheOnly())
	if golangciMulti != "" {
		lint.WithPlatform(lintPlatforms...)
	}

	validateGolangci := c.Target("validate-golangci").
		WithDescription("Validate .golangci.yml schema (does not run Go linter)").
		Inherit(common).
		FromFrontend(lintDF, "validate-golangci").
		WithOutput(bakego.OutputCacheOnly())

	lintGopls := c.Target("lint-gopls").
		Inherit(lint).
		FromFrontend(lintDF, "gopls-analyze")

	c.Target("modernize-fix").
		Inherit(common).
		FromFrontend(lintDF, "modernize-fix").
		WithOutput(bakego.OutputLocal("."))

	validateVendor := c.Target("validate-vendor").
		Inherit(common).
		FromFrontend(vendorDF, "validate").
		WithOutput(bakego.OutputCacheOnly())

	validateDocs := c.Target("validate-docs").
		Inherit(common).
		FromFrontend(docsDF, "validate").
		WithArg("FORMATS", docsFormats).
		WithArg("BUILDX_EXPERIMENTAL", "1").
		WithOutput(bakego.OutputCacheOnly())

	c.Target("validate-authors").
		Inherit(common).
		FromFrontend(authorsDF, "validate").
		WithOutput(bakego.OutputCacheOnly())

	c.Target("update-vendor").
		Inherit(common).
		FromFrontend(vendorDF, "update").
		WithOutput(bakego.OutputLocal("."))

	c.Target("update-docs").
		Inherit(common).
		FromFrontend(docsDF, "update").
		WithArg("FORMATS", docsFormats).
		WithArg("BUILDX_EXPERIMENTAL", "1").
		WithOutput(bakego.OutputLocal("./docs/reference"))

	c.Target("update-authors").
		Inherit(common).
		FromFrontend(authorsDF, "update").
		WithOutput(bakego.OutputLocal("."))

	modOutdated := c.Target("mod-outdated").
		Inherit(common).
		FromFrontend(vendorDF, "outdated").
		WithOutput(bakego.OutputCacheOnly())
	modOutdated.NoCacheFilter = []string{"outdated"}

	c.Target("test").
		Inherit(common).
		FromFrontend(mainDF, "test-coverage").
		WithOutput(bakego.OutputLocal(destdir + "/coverage"))

	binaries := c.Target("binaries").
		Inherit(common).
		FromFrontend(mainDF, "binaries").
		WithOutput(bakego.OutputLocal(destdir + "/build")).
		WithPlatform(llb.Platform(platforms.DefaultSpec()))

	binariesCross := c.Target("binaries-cross").
		Inherit(binaries).
		WithPlatform(crossPlatforms...)

	c.Target("release").
		Inherit(binariesCross).
		FromFrontend(mainDF, "release").
		WithOutput(bakego.OutputLocal(destdir + "/release"))

	image := c.Target("image").
		Inherit(metaHelper, binaries).
		WithOutput(bakego.OutputImage(false, nil))

	c.Target("image-cross").
		Inherit(metaHelper, binariesCross).
		WithOutput(bakego.OutputImage(false, nil))

	c.Target("image-local").
		Inherit(image).
		WithOutput(bakego.OutputDocker())

	integrationTestBase := c.Target("integration-test-base").
		Inherit(common).
		FromFrontend(mainDF, "integration-test-base").
		WithArg("HTTP_PROXY", httpProxy).
		WithArg("HTTPS_PROXY", httpsProxy).
		WithArg("NO_PROXY", noProxy).
		WithOutput(bakego.OutputCacheOnly())
	if testCoverage == "1" {
		integrationTestBase.WithArg("GO_EXTRA_FLAGS", "-cover")
	}
	if testBuildkitTag != "" {
		integrationTestBase.WithArg("BUILDKIT_VERSION", testBuildkitTag)
	}

	c.Target("integration-test").
		Inherit(integrationTestBase).
		FromFrontend(mainDF, "integration-test")

	govuln := c.Target("govulncheck").
		Inherit(common).
		FromFrontend(govulnDF, "output").
		WithOutput(bakego.OutputLocal(destdir))
	govuln.NoCacheFilter = []string{"run"}
	if govulncheckFormat != "" {
		govuln.WithArg("FORMAT", govulncheckFormat)
	}

	c.Default(binaries).WithDescription("Default buildx binary for the local platform")
	c.Group("validate", lint, lintGopls, validateGolangci, validateVendor, validateDocs).
		WithDescription("Run linters, vendor validation, and docs checks")

	return nil
}
