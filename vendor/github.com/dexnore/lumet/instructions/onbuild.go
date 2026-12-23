package instructions

import (
	"context"
	"strings"

	"github.com/pkg/errors"
)

// Onbuild records a string trigger instruction expression in the OCI image
// config and parses it into an Instruction hook to be executed when this image
// is used as the base for a downstream build (Dockerfile ONBUILD).
func Onbuild(expr string) Instruction {
	return InstructionFunc(func(ctx context.Context, s *State) error {
		instr, err := ParseOnBuildInstruction(expr)
		if err != nil {
			return err
		}
		s.Image.Config.OnBuild = append(s.Image.Config.OnBuild, expr)
		s.OnBuildHooks = append(s.OnBuildHooks, instr)
		return nil
	})
}

// OnbuildInstr records both an OCI OnBuild string description and a typed Go
// Instruction callback to be executed automatically when a downstream stage
// inherits from this stage via From or FromStage.
func OnbuildInstr(desc string, instr Instruction) Instruction {
	return InstructionFunc(func(ctx context.Context, s *State) error {
		if instr == nil {
			return errors.New("OnbuildInstr requires a non-nil Instruction")
		}
		if desc != "" {
			if err := validateOnbuildExpr(desc); err != nil {
				return err
			}
			s.Image.Config.OnBuild = append(s.Image.Config.OnBuild, desc)
		}
		s.OnBuildHooks = append(s.OnBuildHooks, instr)
		return nil
	})
}

func validateOnbuildExpr(expr string) error {
	fields := strings.Fields(expr)
	if len(fields) == 0 {
		return errors.New("ONBUILD requires an instruction expression")
	}
	switch strings.ToUpper(fields[0]) {
	case "ONBUILD", "FROM", "MAINTAINER":
		return errors.Errorf("ONBUILD %s is not allowed", strings.ToUpper(fields[0]))
	}
	return nil
}
