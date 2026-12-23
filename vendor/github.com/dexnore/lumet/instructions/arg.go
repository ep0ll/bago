package instructions

import (
	"context"
	"strings"

	"github.com/pkg/errors"
)

var nonEnvArgs = map[string]struct{}{
	"BUILDKIT_SBOM_SCAN_CONTEXT": {},
	"BUILDKIT_SBOM_SCAN_STAGE":   {},
}

// ArgSpec defines a build argument name with an optional default value.
type ArgSpec struct {
	Key   string
	Value *string
}

// ArgDef declares a build argument without a default value (equivalent to ARG NAME).
func ArgDef(name string) ArgSpec {
	return ArgSpec{Key: name}
}

// ArgDefault declares a build argument with a default value (equivalent to ARG NAME=value).
func ArgDefault(name, value string) ArgSpec {
	return ArgSpec{Key: name, Value: &value}
}

// GlobalArg declares global build arguments (usable before FROM).
func GlobalArg(args ...ArgSpec) Instruction {
	return InstructionFunc(func(ctx context.Context, s *State) error {
		for _, spec := range args {
			if spec.Key == "" {
				return errors.New("ARG name cannot be empty")
			}
			val, hasVal := s.BuildArgs[spec.Key]
			if !hasVal && spec.Value != nil {
				expanded, _, err := s.ShellLex.ProcessWord(*spec.Value, s.GlobalArgs)
				if err != nil {
					return err
				}
				val = expanded
				hasVal = true
			}
			if hasVal {
				s.GlobalArgs = s.GlobalArgs.AddOrReplace(spec.Key, val)
			}
		}
		return nil
	})
}

// Arg declares one or more stage-scoped build arguments (Dockerfile ARG).
func Arg(args ...ArgSpec) Instruction {
	return InstructionFunc(func(ctx context.Context, s *State) error {
		commitStrs := make([]string, 0, len(args))
		for _, spec := range args {
			if spec.Key == "" {
				return errors.New("ARG name cannot be empty")
			}

			arg := ArgValue{Key: spec.Key, Value: spec.Value}
			_, hasBuildArg := s.BuildArgs[arg.Key]
			hasDefault := arg.Value != nil

			if !hasDefault && !hasBuildArg {
				if v, ok := s.GlobalArgs.Get(arg.Key); ok {
					arg.Value = &v
				}
			}

			if hasBuildArg {
				v := s.BuildArgs[arg.Key]
				arg.Value = &v
			} else if hasDefault {
				v, err := s.Expand(ctx, *arg.Value)
				if err != nil {
					return err
				}
				arg.Value = &v
			}

			if arg.Value != nil {
				if _, ok := nonEnvArgs[arg.Key]; !ok {
					s.LLB = s.LLB.AddEnv(arg.Key, *arg.Value)
				}
			}

			s.StageArgs = append(s.StageArgs, arg)

			commitStr := arg.Key
			if arg.Value != nil {
				commitStr += "=" + *arg.Value
			}
			commitStrs = append(commitStrs, commitStr)
		}
		s.CommitHistory("ARG "+strings.Join(commitStrs, " "), false)
		return nil
	})
}
