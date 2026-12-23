package instructions

import (
	"context"
	"fmt"

	"github.com/moby/sys/signal"
	"github.com/pkg/errors"
)

// StopSignal sets the system call signal sent to the container to exit
// (Dockerfile STOPSIGNAL).
func StopSignal(sig string) Instruction {
	return InstructionFunc(func(ctx context.Context, s *State) error {
		if s.Platform.OS == "windows" {
			return errors.New("STOPSIGNAL is not supported on Windows")
		}
		expanded, err := s.Expand(ctx, sig)
		if err != nil {
			return err
		}
		if _, err := signal.ParseSignal(expanded); err != nil {
			return err
		}
		s.Image.Config.StopSignal = expanded
		s.CommitHistory(fmt.Sprintf("STOPSIGNAL %s", expanded), false)
		return nil
	})
}
