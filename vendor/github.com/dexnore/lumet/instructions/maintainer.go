package instructions

import (
	"context"
	"fmt"
)

// Maintainer sets the image author metadata (deprecated Dockerfile MAINTAINER).
func Maintainer(name string) Instruction {
	return InstructionFunc(func(ctx context.Context, s *State) error {
		s.Image.Author = name
		s.CommitHistory(fmt.Sprintf("MAINTAINER %s", name), false)
		return nil
	})
}
