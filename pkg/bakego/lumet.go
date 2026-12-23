// Package bakego Lumet integration connects Lumet's decoupled BuildKit
// instructions (github.com/dexnore/lumet/instructions) and context helpers
// directly into bago targets alongside BuildKit LLB and Dockerfiles.
package bakego

import (
	"context"
	"fmt"

	"github.com/dexnore/lumet/instructions"
	"github.com/moby/buildkit/client/llb"
)

// LumetStageFunc builds a Lumet *instructions.State from a programmable bakego.Context.
type LumetStageFunc func(c *Context) (*instructions.State, error)

// WithLumet attaches a pre-built Lumet *instructions.State as this target's
// build graph. Its finalized LLB state becomes the target's BuildKit state.
func (t *Target) WithLumet(st *instructions.State) *Target {
	if st == nil {
		return t
	}
	t.LLB = func(c *Context) (llb.State, error) {
		res := st.Finalize()
		return res.LLB, nil
	}
	return t
}

// WithLumetFunc attaches a lazy Lumet stage builder function to this target.
func (t *Target) WithLumetFunc(fn LumetStageFunc) *Target {
	if fn == nil {
		return t
	}
	t.LLB = func(c *Context) (llb.State, error) {
		st, err := fn(c)
		if err != nil {
			return llb.Scratch(), err
		}
		if st == nil {
			return llb.Scratch(), fmt.Errorf("target %q: LumetStageFunc returned nil *instructions.State", t.Name)
		}
		res := st.Finalize()
		return res.LLB, nil
	}
	return t
}

// WithInstructions constructs a Lumet stage from a slice of instructions.Instruction
// values and attaches it as this target's BuildKit LLB graph.
func (t *Target) WithInstructions(instrs []instructions.Instruction, opts ...instructions.StateOption) *Target {
	t.LLB = func(c *Context) (llb.State, error) {
		baseOpts := make([]instructions.StateOption, 0, len(opts)+2)
		if len(t.Args) > 0 {
			baseOpts = append(baseOpts, instructions.WithBuildArgs(t.Args))
		}
		if len(t.Labels) > 0 {
			baseOpts = append(baseOpts, instructions.WithLabels(t.Labels))
		}
		if len(t.Platforms) > 0 {
			baseOpts = append(baseOpts, instructions.WithPlatform(t.Platforms[0]))
		}
		baseOpts = append(baseOpts, opts...)

		st, err := instructions.BuildStage(c.Context, instrs, baseOpts...)
		if err != nil {
			return llb.Scratch(), err
		}
		return st.Finalize().LLB, nil
	}
	return t
}

// LumetStageContext wraps a Lumet *instructions.State as a typed ContextSource
// so Dockerfile targets, other Lumet stages, or raw LLB targets can COPY/mount
// directly from it.
func LumetStageContext(st *instructions.State) ContextSource {
	if st == nil {
		return llbContext{State: llb.Scratch()}
	}
	return llbContext{State: st.Finalize().LLB}
}

// BuildStage is a convenience helper wrapping instructions.BuildStage with the
// programmable bakego.Context.
func (c *Context) BuildStage(instrs []instructions.Instruction, opts ...instructions.StateOption) (*instructions.State, error) {
	ctx := context.Background()
	if c != nil && c.Context != nil {
		ctx = c.Context
	}
	return instructions.BuildStage(ctx, instrs, opts...)
}
