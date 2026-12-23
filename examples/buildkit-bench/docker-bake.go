package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/dexnore/bago/pkg/bakego"
)

func main() {
	if err := Configure(bakego.Active()); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

type refItem struct {
	Key   string
	Value string
}

func parseRefs(raw string) []refItem {
	parts := strings.Split(raw, ",")
	out := make([]refItem, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if k, v, ok := strings.Cut(p, "="); ok {
			out = append(out, refItem{Key: strings.TrimSpace(k), Value: strings.TrimSpace(v)})
		} else {
			out = append(out, refItem{Key: p, Value: p})
		}
	}
	return out
}

func sanitize(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	return b.String()
}

func gitRefURL(repo, ref string) string {
	if pr, ok := strings.CutPrefix(ref, "pr-"); ok && pr != "" {
		return fmt.Sprintf("https://github.com/%s.git#refs/pull/%s/merge", repo, pr)
	}
	return fmt.Sprintf("https://github.com/%s.git#%s", repo, ref)
}

func Configure(c *bakego.Context) error {
	cacheRepo := c.SetVar("BUILDKIT_CACHE_REPO", "moby/buildkit-bench-cache")
	bkRepo := c.SetVar("BUILDKIT_REPO", "moby/buildkit")
	bkRefsRaw := c.SetVar("BUILDKIT_REFS", "master")
	bkTarget := c.SetVar("BUILDKIT_TARGET", "binaries")
	bxRepo := c.SetVar("BUILDX_REPO", "docker/buildx")
	bxRefsRaw := c.SetVar("BUILDX_REFS", "master")
	bxTarget := c.SetVar("BUILDX_TARGET", "binaries")
	websitePublicPath := c.SetVar("WEBSITE_PUBLIC_PATH", "")

	common := bakego.NewTarget("_common").
		WithArg("BUILDKIT_CONTEXT_KEEP_GIT_DIR", "1")

	buildRefAggregator := func(name, prefix, repo, targetStage, cachePrefix string, refs []refItem) *bakego.Target {
		agg := c.Target(name).
			WithDescription(fmt.Sprintf("Aggregate %s binaries across %d ref(s)", prefix, len(refs))).
			WithOutput(bakego.OutputCacheOnly())

		dfLines := []string{"FROM scratch"}
		for _, item := range refs {
			sanitized := sanitize(item.Value)
			tgtName := fmt.Sprintf("%s-build-%s", prefix, sanitized)
			built := c.Target(tgtName).
				Inherit(common).
				FromFrontend(bakego.Dockerfile("Dockerfile",
					bakego.WithFrontendContext(bakego.GitContext(gitRefURL(repo, item.Value))),
				), targetStage).
				WithCacheFrom(bakego.CacheRegistry(fmt.Sprintf("%s:%s-%s", cacheRepo, cachePrefix, sanitized), "")).
				WithCacheTo(bakego.Cache{Type: "inline"})

			agg.WithNamedContext(tgtName, bakego.TargetContext(built))
			dfLines = append(dfLines, fmt.Sprintf("COPY --link --from=%s / /%s", tgtName, item.Key))
		}
		agg.WithDockerfileInline(strings.Join(dfLines, "\n") + "\n")
		return agg
	}

	bkBins := buildRefAggregator("buildkit-binaries", "buildkit", bkRepo, bkTarget, "bkbins", parseRefs(bkRefsRaw))
	bxBins := buildRefAggregator("buildx-binaries", "buildx", bxRepo, bxTarget, "bxbins", parseRefs(bxRefsRaw))

	testsBase := c.Target("tests-base").
		Inherit(common).
		FromFrontend(bakego.Dockerfile("Dockerfile"), "tests-base").
		WithCacheFrom(bakego.CacheRegistry(cacheRepo+":tests-base", "")).
		WithCacheTo(bakego.Cache{Type: "inline"}).
		WithOutput(bakego.OutputCacheOnly())

	testsBK := c.Target("tests-buildkit").
		Inherit(testsBase).
		FromFrontend(bakego.Dockerfile("Dockerfile"), "tests").
		WithNamedContext("buildkit-binaries", bakego.TargetContext(bkBins))

	testsBX := c.Target("tests-buildx").
		Inherit(testsBase).
		FromFrontend(bakego.Dockerfile("Dockerfile"), "tests").
		WithNamedContext("buildx-binaries", bakego.TargetContext(bxBins))

	website := c.Target("website").
		FromFrontend(bakego.Dockerfile("Dockerfile",
			bakego.WithFrontendContext(bakego.LocalContext("./website")),
		), "build-update").
		WithOutput(bakego.OutputLocal("./bin/website"))
	if websitePublicPath != "" {
		website.WithArg("WEBSITE_PUBLIC_PATH", websitePublicPath)
	}

	c.Default(testsBK, testsBX).WithDescription("Run buildkit and buildx benchmark suites")
	c.Group("binaries", bkBins, bxBins).WithDescription("Build benchmark binaries only")
	return nil
}
