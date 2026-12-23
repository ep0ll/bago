package instructions

import (
	"context"
	"fmt"
)

// User sets the user (and optional group) for subsequent RUN/WORKDIR
// instructions and container runtime (Dockerfile USER).
func User(user string) Instruction {
	return InstructionFunc(func(ctx context.Context, s *State) error {
		u, err := s.Expand(ctx, user)
		if err != nil {
			return err
		}
		s.LLB = s.LLB.User(u)
		s.Image.Config.User = u
		s.CommitHistory(fmt.Sprintf("USER %s", u), false)
		return nil
	})
}
