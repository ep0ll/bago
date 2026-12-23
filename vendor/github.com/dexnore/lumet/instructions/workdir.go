package instructions

import (
	"context"

	"github.com/moby/buildkit/client/llb"
	"github.com/moby/buildkit/util/system"
	"github.com/pkg/errors"
)

// Workdir sets the working directory for subsequent instructions and creates it
// in the LLB filesystem if it is not "/" (Dockerfile WORKDIR).
func Workdir(dir string, opts ...llb.ConstraintsOpt) Instruction {
	return InstructionFunc(func(ctx context.Context, s *State) error {
		expanded, err := s.Expand(ctx, dir)
		if err != nil {
			return err
		}
		s.WorkdirSet = true

		wd, err := system.NormalizeWorkdir(s.Image.Config.WorkingDir, expanded, s.Platform.OS)
		if err != nil {
			return errors.Wrap(err, "normalizing workdir")
		}
		s.Image.Config.WorkingDir = wd

		slashWD := system.ToSlash(wd, s.Platform.OS)
		s.LLB = s.LLB.Dir(slashWD)

		withLayer := false
		if slashWD != "/" {
			mkdirOpts := []llb.MkdirOption{llb.WithParents(true)}
			if user := s.Image.Config.User; user != "" {
				mkdirOpts = append(mkdirOpts, llb.WithUser(user))
			}
			if s.Epoch != nil {
				mkdirOpts = append(mkdirOpts, llb.WithCreatedTime(*s.Epoch))
			}
			rawCmd := "WORKDIR " + slashWD
			fileOpts := []llb.ConstraintsOpt{
				llb.WithCustomName(s.prefixCommand(rawCmd)),
				dfCmd(rawCmd),
				llb.Platform(s.Platform),
			}
			fileOpts = append(fileOpts, s.Constraints...)
			fileOpts = append(fileOpts, opts...)
			s.LLB = s.LLB.File(
				llb.Mkdir(slashWD, 0755, mkdirOpts...),
				fileOpts...,
			)
			withLayer = true
		}

		s.CommitHistory("WORKDIR "+slashWD, withLayer)
		return nil
	})
}
