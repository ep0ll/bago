package bakego

import (
	"context"
	"strings"
	"testing"

	"github.com/dexnore/lumet/instructions"
	"github.com/dexnore/lumet/instructions/from"
)

func TestLumetInstructionsTarget(t *testing.T) {
	c := NewContext(context.Background())

	base, err := c.BuildStage([]instructions.Instruction{
		instructions.FromScratch(from.Options{As: "base"}),
		instructions.Env(instructions.Pair("APP_ENV", "prod")),
		instructions.Label(instructions.Pair("org.example.app", "bago")),
	})
	if err != nil {
		t.Fatalf("BuildStage failed: %v", err)
	}

	svc := c.Target("svc").
		WithPlatform(PlatformLinuxAMD64).
		WithLumet(base)

	consumer := c.Target("consumer").
		WithDockerfile("Dockerfile.consumer").
		WithNamedContext("base", LumetStageContext(base))

	c.Default(svc, consumer)

	resolved, err := c.Resolve(nil, nil, nil)
	if err != nil {
		t.Fatalf("Resolve failed: %v", err)
	}
	if _, ok := resolved.LLBStates["svc"]; !ok {
		t.Fatalf("expected LLB state for lumet target svc")
	}
	if _, ok := resolved.NamedLLBInputs["consumer"]["base"]; !ok {
		t.Fatalf("expected LumetStageContext named LLB input on consumer")
	}

	bo, err := resolved.ToBuildOpts(nil)
	if err != nil {
		t.Fatalf("ToBuildOpts failed: %v", err)
	}
	if bo["svc"].Inputs.ContextState == nil {
		t.Fatalf("expected ContextState for lumet target svc")
	}
	if !strings.Contains(bo["svc"].Inputs.DockerfileInline, "FROM scratch") {
		t.Fatalf("expected synthesized DockerfileInline for lumet target svc")
	}
	if bo["consumer"].Inputs.NamedContexts["base"].State == nil {
		t.Fatalf("expected NamedContexts[base].State on consumer")
	}
}
