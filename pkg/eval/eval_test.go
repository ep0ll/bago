package eval

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dexnore/bago/pkg/bakego"
)

func TestEvalMultiTargetExample(t *testing.T) {
	bctx := bakego.NewContext(context.Background())
	bctx.Vars["TAG"] = "v2.0.0"

	example := filepath.Join("..", "..", "examples", "multi-target", "docker-bake.go")
	if err := EvalFiles(bctx, []string{example}, Options{}); err != nil {
		t.Fatalf("EvalFiles failed: %v", err)
	}

	resolved, err := bctx.Resolve([]string{"all"}, nil, nil)
	if err != nil {
		t.Fatalf("Resolve failed: %v", err)
	}
	for _, want := range []string{"api", "web", "codegen", "api-builder", "api-staging", "api-prod"} {
		if _, ok := resolved.Targets[want]; !ok {
			t.Fatalf("missing expected target %q", want)
		}
	}
	if _, ok := resolved.LLBStates["codegen"]; !ok {
		t.Fatalf("expected evaluated LLB state for codegen")
	}
}

func TestEvalConfigureErrorReturned(t *testing.T) {
	src := `package main

import (
	"errors"
	"os"

	"github.com/dexnore/bago/pkg/bakego"
)

func main() {
	os.Exit(99)
}

func Configure(c *bakego.Context) error {
	return errors.New("boom")
}
`
	bctx := bakego.NewContext(context.Background())
	err := New(Options{}).EvalSource(bctx, "err.go", src)
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("expected boom error, got: %v", err)
	}
}
