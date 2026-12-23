package instructions

import (
	"context"
	"fmt"
	"slices"
)

// Shell overrides the default shell used for shell-form RUN, CMD, and
// ENTRYPOINT instructions (Dockerfile SHELL).
func Shell(args ...string) Instruction {
	return InstructionFunc(func(ctx context.Context, s *State) error {
		s.Image.Config.Shell = slices.Clone(args)
		s.CommitHistory(fmt.Sprintf("SHELL %v", args), false)
		return nil
	})
}
