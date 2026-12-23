package instructions

import (
	"bytes"
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/pkg/errors"
)

// Label sets one or more OCI image labels (Dockerfile LABEL).
func Label(kvs ...KV) Instruction {
	return InstructionFunc(func(ctx context.Context, s *State) error {
		if len(kvs) == 0 {
			return nil
		}
		if s.Image.Config.Labels == nil {
			s.Image.Config.Labels = make(map[string]string, len(kvs))
		}
		commitMsg := bytes.NewBufferString("LABEL")
		for _, kv := range kvs {
			if kv.Key == "" {
				return errors.New("LABEL key cannot be empty")
			}
			k, err := s.Expand(ctx, kv.Key)
			if err != nil {
				return err
			}
			v, err := s.Expand(ctx, kv.Value)
			if err != nil {
				return err
			}
			s.Image.Config.Labels[k] = v
			commitMsg.WriteString(" " + k + "=" + v)
		}
		s.CommitHistory(commitMsg.String(), false)
		return nil
	})
}

// LabelMap sets OCI image labels from a map in deterministic key order.
func LabelMap(m map[string]string) Instruction {
	keys := slices.Collect(maps.Keys(m))
	slices.Sort(keys)
	kvs := make([]KV, 0, len(keys))
	for _, k := range keys {
		kvs = append(kvs, KV{Key: k, Value: m[k]})
	}
	return Label(kvs...)
}

// UnsetLabel removes one or more OCI image labels (Dockerfile LABEL --unset).
func UnsetLabel(keys ...string) Instruction {
	return InstructionFunc(func(ctx context.Context, s *State) error {
		expanded := make([]string, 0, len(keys))
		for _, raw := range keys {
			k, err := s.Expand(ctx, raw)
			if err != nil {
				return err
			}
			if k == "" {
				return errors.New("LABEL --unset names cannot be blank")
			}
			delete(s.Image.Config.Labels, k)
			expanded = append(expanded, k)
		}
		s.CommitHistory("LABEL --unset "+strings.Join(expanded, " "), false)
		return nil
	})
}
