package instructions

import (
	"context"
	"fmt"
	"path"
	"slices"

	"github.com/pkg/errors"
)

// Volume declares one or more mount points in the OCI image configuration
// (Dockerfile VOLUME).
func Volume(paths ...string) Instruction {
	return InstructionFunc(func(ctx context.Context, s *State) error {
		expanded := make([]string, 0, len(paths))
		for _, p := range paths {
			ep, err := s.Expand(ctx, p)
			if err != nil {
				return err
			}
			expanded = append(expanded, ep)
		}
		if slices.Contains(expanded, "") {
			return errors.New("VOLUME specified cannot be an empty string")
		}
		if s.Image.Config.Volumes == nil {
			s.Image.Config.Volumes = make(map[string]struct{}, len(expanded))
		}
		for _, v := range expanded {
			s.Image.Config.Volumes[v] = struct{}{}
		}
		s.CommitHistory(fmt.Sprintf("VOLUME %v", expanded), false)
		return nil
	})
}

// UnsetVolume removes one or more volume mount points from the OCI image
// configuration (Dockerfile VOLUME --unset).
func UnsetVolume(paths ...string) Instruction {
	return InstructionFunc(func(ctx context.Context, s *State) error {
		expanded := make([]string, 0, len(paths))
		for _, p := range paths {
			ep, err := s.Expand(ctx, p)
			if err != nil {
				return err
			}
			expanded = append(expanded, ep)
		}
		if slices.Contains(expanded, "") {
			return errors.New("VOLUME specified cannot be an empty string")
		}
		for _, v := range expanded {
			clean := path.Clean(v)
			for k := range s.Image.Config.Volumes {
				if path.Clean(k) == clean {
					delete(s.Image.Config.Volumes, k)
				}
			}
		}
		s.CommitHistory(fmt.Sprintf("VOLUME --unset %v", expanded), false)
		return nil
	})
}
