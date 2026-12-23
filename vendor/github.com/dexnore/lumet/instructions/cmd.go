package instructions

import (
	"context"
	"fmt"
	"slices"
)

// Cmd sets the default exec-form command for the container (Dockerfile CMD ["..."]).
func Cmd(args ...string) Instruction {
	return InstructionFunc(func(ctx context.Context, s *State) error {
		s.CmdSet = true
		s.Image.Config.Cmd = slices.Clone(args)
		s.Image.Config.ArgsEscaped = true //nolint:staticcheck // Docker image spec compatibility
		s.CommitHistory(fmt.Sprintf("CMD %q", s.Image.Config.Cmd), false)
		return nil
	})
}

// CmdShell sets the default shell-form command for the container (Dockerfile CMD ...),
// prepending the stage's configured SHELL or platform default shell.
func CmdShell(cmd string) Instruction {
	return InstructionFunc(func(ctx context.Context, s *State) error {
		s.CmdSet = true
		args := withShell(s.Image, []string{cmd})
		s.Image.Config.Cmd = args
		s.Image.Config.ArgsEscaped = true //nolint:staticcheck // Docker image spec compatibility
		s.CommitHistory(fmt.Sprintf("CMD %q", args), false)
		return nil
	})
}
