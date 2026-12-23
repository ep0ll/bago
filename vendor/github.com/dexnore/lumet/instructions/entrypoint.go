package instructions

import (
	"context"
	"fmt"
	"slices"
)

// Entrypoint sets the exec-form entrypoint for the container
// (Dockerfile ENTRYPOINT ["..."]). Clears any inherited Cmd if Cmd has not
// been set in this stage.
func Entrypoint(args ...string) Instruction {
	return InstructionFunc(func(ctx context.Context, s *State) error {
		s.EntrypointSet = true
		s.Image.Config.Entrypoint = slices.Clone(args)
		if !s.CmdSet {
			s.Image.Config.Cmd = nil
		}
		s.CommitHistory(fmt.Sprintf("ENTRYPOINT %q", s.Image.Config.Entrypoint), false)
		return nil
	})
}

// EntrypointShell sets the shell-form entrypoint for the container
// (Dockerfile ENTRYPOINT ...), prepending the stage's configured SHELL or
// platform default shell.
func EntrypointShell(cmd string) Instruction {
	return InstructionFunc(func(ctx context.Context, s *State) error {
		s.EntrypointSet = true
		args := withShell(s.Image, []string{cmd})
		s.Image.Config.Entrypoint = args
		if !s.CmdSet {
			s.Image.Config.Cmd = nil
		}
		s.CommitHistory(fmt.Sprintf("ENTRYPOINT %q", args), false)
		return nil
	})
}
