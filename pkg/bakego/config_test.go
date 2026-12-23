package bakego

import (
	"context"
	"strings"
	"testing"

	"github.com/moby/buildkit/client/llb"
)

type mockStageResolver struct {
	outline *Outline
	targets []FrontendTarget
	state   llb.State
}

func (m *mockStageResolver) Outline(ctx context.Context, fe *Frontend, target string) (*Outline, error) {
	return m.outline, nil
}

func (m *mockStageResolver) ListTargets(ctx context.Context, fe *Frontend) ([]FrontendTarget, error) {
	return m.targets, nil
}

func (m *mockStageResolver) StageState(ctx context.Context, stage *StageRef) (llb.State, error) {
	return m.state, nil
}

func TestPointerInheritanceAndStageLLB(t *testing.T) {
	baseStageState := llb.Scratch().File(llb.Mkfile("/from-stage.txt", 0o644, []byte("ok")))
	resolver := &mockStageResolver{
		outline: &Outline{
			Name: "builder",
			Args: []OutlineArg{{Name: "GO_VERSION", Value: "1.25"}},
		},
		targets: []FrontendTarget{
			{Name: "builder"},
			{Name: "final", Default: true},
		},
		state: baseStageState,
	}

	c := NewContext(context.Background())
	c.StageResolver = resolver
	tag := c.SetVar("TAG", "v1.2.3")

	common := NewTarget("_common").
		WithPlatform(PlatformLinuxAMD64, PlatformLinuxARM64).
		WithLabel("org.opencontainers.image.version", tag).
		WithOutput(OutputDocker())

	apiDF := Dockerfile("Dockerfile.api", WithFrontendArg("GO_VERSION", "1.25"))
	builderStage := apiDF.Stage("builder")

	outline, err := apiDF.Outline(c, "builder")
	if err != nil {
		t.Fatalf("Outline failed: %v", err)
	}
	if outline.Name != "builder" {
		t.Fatalf("expected outline name builder, got %q", outline.Name)
	}

	codegen := c.Target("codegen").WithLLB(func(ctx *Context) (llb.State, error) {
		return llb.Scratch().File(llb.Mkfile("/gen/info.txt", 0o644, []byte(tag))), nil
	})

	api := c.Target("api").
		Inherit(common).
		InheritStage(builderStage).
		WithNamedContext("gen", TargetContext(codegen)).
		WithNamedContext("builder", StageContext(builderStage)).
		WithTag("local/api:" + tag)

	c.Default(api)

	resolved, err := c.Resolve(nil, []string{"api.args.ENV=prod"}, nil)
	if err != nil {
		t.Fatalf("Resolve failed: %v", err)
	}

	if _, ok := resolved.Targets["api"]; !ok {
		t.Fatalf("expected api in resolved targets")
	}
	if _, ok := resolved.Targets["codegen"]; !ok {
		t.Fatalf("expected linked codegen in resolved targets")
	}
	if _, ok := resolved.LLBStates["codegen"]; !ok {
		t.Fatalf("expected LLB state for codegen")
	}
	if _, ok := resolved.StageRefs["api"]; !ok {
		t.Fatalf("expected StageRef metadata for api")
	}

	bo, err := resolved.ToBuildOpts(nil)
	if err != nil {
		t.Fatalf("ToBuildOpts failed: %v", err)
	}
	if bo["codegen"].Inputs.ContextState == nil {
		t.Fatalf("expected ContextState for LLB target codegen")
	}
	if !strings.Contains(bo["codegen"].Inputs.DockerfileInline, "FROM scratch") {
		t.Fatalf("expected synthesized DockerfileInline for codegen")
	}
	if bo["api"].Inputs.NamedContexts["builder"].State == nil {
		t.Fatalf("expected resolved StageRef LLB state in api named context 'builder'")
	}
}

func TestGroupCompositionAndMatrix(t *testing.T) {
	c := NewContext(context.Background())
	base := NewTarget("base").WithPlatform(PlatformLinuxAMD64)

	targets := c.Matrix(map[string][]string{
		"service": {"api", "web"},
		"env":     {"staging", "prod"},
	}, func(combo map[string]string) *Target {
		return NewTarget(combo["service"] + "-" + combo["env"]).
			Inherit(base).
			WithArg("ENV", combo["env"])
	})

	if len(targets) != 4 {
		t.Fatalf("expected 4 matrix targets, got %d", len(targets))
	}

	prodGroup := c.Group("prod", targets[1], targets[3])
	c.Group("all").AddGroups(prodGroup)

	resolved, err := c.Resolve([]string{"all"}, nil, nil)
	if err != nil {
		t.Fatalf("Resolve group failed: %v", err)
	}
	if len(resolved.Targets) != 2 {
		t.Fatalf("expected 2 targets in nested group all, got %d", len(resolved.Targets))
	}
}
