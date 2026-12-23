// Package instructions provides a decoupled, idiomatic Go API for BuildKit
// Dockerfile instructions. Every instruction is a Go function returning a
// callback implementing the Instruction interface, which mutates a State to
// produce LLB operations, LLB descriptions, OCI image config, and image history.
package instructions

import (
	"context"

	"github.com/moby/buildkit/client/llb"
	"github.com/moby/buildkit/frontend/dockerfile/parser"
	"github.com/moby/buildkit/solver/pb"
)

// Instruction applies a single build step to a State, updating its LLB state,
// LLB metadata/descriptions, OCI image config, and image history.
type Instruction interface {
	Apply(ctx context.Context, s *State) error
}

// InstructionFunc is a function type that implements Instruction.
type InstructionFunc func(ctx context.Context, s *State) error

// Apply invokes f(ctx, s).
func (f InstructionFunc) Apply(ctx context.Context, s *State) error {
	return f(ctx, s)
}

// ApplyAll applies a sequence of instructions to s in order, stopping at the
// first error.
func ApplyAll(ctx context.Context, s *State, instrs ...Instruction) error {
	for _, instr := range instrs {
		if instr == nil {
			continue
		}
		if err := instr.Apply(ctx, s); err != nil {
			return err
		}
	}
	return nil
}

// BuildStage creates a new State using opts, applies all instructions in order,
// and returns the resulting State.
func BuildStage(ctx context.Context, instrs []Instruction, opts ...StateOption) (*State, error) {
	s := NewState(opts...)
	s.CmdTotal = len(instrs)
	if err := ApplyAll(ctx, s, instrs...); err != nil {
		return nil, err
	}
	return s, nil
}

// WithConstraints wraps instr so that opts are attached to any LLB operations
// it emits. Previous constraints on s are preserved and restored after Apply.
func WithConstraints(instr Instruction, opts ...llb.ConstraintsOpt) Instruction {
	if instr == nil || len(opts) == 0 {
		return instr
	}
	return InstructionFunc(func(ctx context.Context, s *State) error {
		prev := s.Constraints
		s.Constraints = append(append([]llb.ConstraintsOpt(nil), prev...), opts...)
		defer func() { s.Constraints = prev }()
		return instr.Apply(ctx, s)
	})
}

// WithLocation wraps instr with a source location constraint from sm and
// ranges, so BuildKit can map LLB operations back to source lines.
func WithLocation(instr Instruction, sm *llb.SourceMap, ranges ...parser.Range) Instruction {
	if instr == nil || sm == nil || len(ranges) == 0 {
		return instr
	}
	locs := make([]*pb.Range, 0, len(ranges))
	for _, r := range ranges {
		locs = append(locs, &pb.Range{
			Start: &pb.Position{Line: int32(r.Start.Line), Character: int32(r.Start.Character)},
			End:   &pb.Position{Line: int32(r.End.Line), Character: int32(r.End.Character)},
		})
	}
	return WithConstraints(instr, sm.Location(locs))
}
