package bakego

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/moby/buildkit/client/llb"
)

func TestSanitizeAndValidateTargetName(t *testing.T) {
	if got := sanitizeTargetName("api.service.v1"); got != "api_service_v1" {
		t.Fatalf("sanitizeTargetName = %q, want api_service_v1", got)
	}
	if err := validateTargetName("api_service-v1"); err != nil {
		t.Fatalf("unexpected error for valid name: %v", err)
	}
	if err := validateTargetName("api.service"); err == nil {
		t.Fatal("expected error for dot in target name")
	}
}

func TestEnvLookupAllowed(t *testing.T) {
	t.Setenv(envDisableVarsEnvLookup, "")
	if !envLookupAllowed() {
		t.Fatal("expected env lookup allowed by default")
	}
	t.Setenv(envDisableVarsEnvLookup, "true")
	if envLookupAllowed() {
		t.Fatal("expected env lookup disabled when set to true")
	}
	t.Setenv(envDisableVarsEnvLookup, "0")
	if !envLookupAllowed() {
		t.Fatal("expected env lookup allowed when set to 0")
	}
}

func TestIsSubsetAndRemoveDupesStr(t *testing.T) {
	if !isSubset([]string{"a", "b"}, []string{"c", "b", "a"}) {
		t.Fatal("expected subset check to pass")
	}
	if isSubset([]string{"a", "d"}, []string{"a", "b"}) {
		t.Fatal("expected subset check to fail")
	}
	got := removeDupesStr([]string{"x", "y", "x", "z", "y"})
	want := []string{"x", "y", "z"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("removeDupesStr = %v, want %v", got, want)
	}
}

func TestRemoteURLWithSubdir(t *testing.T) {
	base := "git://git.local/org/repo.git"
	if got := remoteURLWithSubdir(base, "./sub/dir/"); got != base+"#:sub/dir" {
		t.Fatalf("got %q, want %q", got, base+"#:sub/dir")
	}
	withRef := base + "#main:old"
	if got := remoteURLWithSubdir(withRef, "new/path"); got != base+"#main:new/path" {
		t.Fatalf("got %q, want %q", got, base+"#main:new/path")
	}
	if got := remoteURLWithSubdir(base, "."); got != base {
		t.Fatalf("got %q, want unchanged %q", got, base)
	}
}

func TestLocalPathAndGitAuthHelpers(t *testing.T) {
	if !isLocalPath("./app") {
		t.Fatal("expected ./app to be local")
	}
	if isLocalPath("git://git.local/org/repo.git") {
		t.Fatal("expected git URL not to be local")
	}
	if isLocalPath("target:base") {
		t.Fatal("expected target: link not to be local")
	}
	if isLocalPath("docker-image://alpine:3") {
		t.Fatal("expected docker-image:// not to be local")
	}

	paths := collectLocalPathsFromTarget("./app", "cwd://Dockerfile", map[string]string{
		"a": "./shared",
		"b": "target:dep",
		"c": "./shared",
	})
	if strings.Join(paths, ",") != "./app,./shared" {
		t.Fatalf("collectLocalPathsFromTarget = %v", paths)
	}

	if got := gitAuthHostFromURL("git@GIT.LOCAL:org/repo.git"); got != "git.local" {
		t.Fatalf("gitAuthHostFromURL = %q, want git.local", got)
	}
	if !shouldAttachGitAuthSecrets("git://git.local/org/a.git", "git@GIT.LOCAL:org/b.git") {
		t.Fatal("expected matching git hosts to attach auth secrets")
	}
	if shouldAttachGitAuthSecrets("git://git.local/org/a.git", "git://other.local/org/b.git") {
		t.Fatal("expected mismatched git hosts not to attach auth secrets")
	}
}

func TestResolveLinkedTargetParityAndJSONEscaping(t *testing.T) {
	c := NewContext(context.Background())
	dep := c.Target("dep").
		WithAllow("security.insecure").
		WithPlatform(llb.LinuxAmd64, llb.LinuxArm64)
	app := c.Target("app").
		WithNamedContext("dep", TargetContext(dep)).
		WithArg("FOO", "${BAR}").
		WithLabel("msg", "%{hello}").
		WithPlatform(llb.LinuxAmd64, llb.LinuxArm64)
	c.Default(app)

	res, err := c.Resolve(nil, nil, nil)
	if err != nil {
		t.Fatalf("Resolve failed: %v", err)
	}

	if !res.Linked["dep"] {
		t.Fatal("expected dep to be marked linked-only")
	}
	if len(res.Targets["dep"].Outputs) != 1 || res.Targets["dep"].Outputs[0].Type != "cacheonly" {
		t.Fatalf("expected linked dep to default to cacheonly output, got %+v", res.Targets["dep"].Outputs)
	}
	if len(res.Targets["app"].Entitlements) != 1 || res.Targets["app"].Entitlements[0] != "security.insecure" {
		t.Fatalf("expected app to inherit security.insecure from dep, got %v", res.Targets["app"].Entitlements)
	}

	data, err := res.MarshalJSON()
	if err != nil {
		t.Fatalf("MarshalJSON failed: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("invalid JSON output: %v", err)
	}
	if !strings.Contains(string(data), "$${BAR}") || !strings.Contains(string(data), "%%{hello}") {
		t.Fatalf("expected escaped interpolation sequences in JSON, got:\n%s", string(data))
	}
	if *res.Targets["app"].Args["FOO"] != "${BAR}" {
		t.Fatalf("MarshalJSON mutated target arg to %q", *res.Targets["app"].Args["FOO"])
	}
}

func TestResolveLinkedMultiPlatformSubsetError(t *testing.T) {
	c := NewContext(context.Background())
	dep := c.Target("dep").WithPlatform(llb.LinuxAmd64, llb.LinuxS390x)
	app := c.Target("app").
		WithNamedContext("dep", TargetContext(dep)).
		WithPlatform(llb.LinuxAmd64, llb.LinuxArm64)
	c.Default(app)

	if _, err := c.Resolve(nil, nil, nil); err == nil {
		t.Fatal("expected multi-platform subset error")
	}
}

func TestResolveNetworkHostEntitlementAndArgsEnvOverride(t *testing.T) {
	t.Setenv("MY_ENV_ARG", "from-env")
	t.Setenv(envDisableVarsEnvLookup, "")

	c := NewContext(context.Background())
	app := c.Target("app")
	app.NetworkMode = "host"
	c.Default(app)

	res, err := c.Resolve(nil, []string{"app.args.MY_ENV_ARG"}, nil)
	if err != nil {
		t.Fatalf("Resolve failed: %v", err)
	}
	bt := res.Targets["app"]
	if len(bt.Entitlements) != 1 || bt.Entitlements[0] != "network.host" {
		t.Fatalf("expected auto network.host entitlement, got %v", bt.Entitlements)
	}
	if bt.Args["MY_ENV_ARG"] == nil || *bt.Args["MY_ENV_ARG"] != "from-env" {
		t.Fatalf("expected MY_ENV_ARG=from-env override, got %v", bt.Args["MY_ENV_ARG"])
	}
}

func TestToBuildOptsRejectsStdinContextAndDockerfile(t *testing.T) {
	c := NewContext(context.Background())
	app := c.Target("app").WithContext(LocalContext("-"))
	c.Default(app)

	res, err := c.Resolve(nil, nil, nil)
	if err != nil {
		t.Fatalf("Resolve failed: %v", err)
	}
	if _, err := res.ToBuildOpts(nil); err == nil {
		t.Fatal("expected error for '-' context")
	}

	c2 := NewContext(context.Background())
	app2 := c2.Target("app").WithDockerfile("-")
	c2.Default(app2)

	res2, err := c2.Resolve(nil, nil, nil)
	if err != nil {
		t.Fatalf("Resolve failed: %v", err)
	}
	if _, err := res2.ToBuildOpts(nil); err == nil {
		t.Fatal("expected error for '-' dockerfile")
	}
}
