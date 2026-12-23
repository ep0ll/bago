package instructions

import (
	"bytes"
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/pkg/errors"
)

// KV represents a key-value pair for ENV and LABEL instructions.
type KV struct {
	Key   string
	Value string
}

// Pair constructs a KV pair.
func Pair(key, value string) KV {
	return KV{Key: key, Value: value}
}

// Env sets one or more environment variables in both the LLB state and the
// OCI image configuration (Dockerfile ENV).
func Env(kvs ...KV) Instruction {
	return InstructionFunc(func(ctx context.Context, s *State) error {
		if len(kvs) == 0 {
			return nil
		}
		commitMsg := bytes.NewBufferString("ENV")
		for _, kv := range kvs {
			if kv.Key == "" {
				return errors.New("ENV key cannot be empty")
			}
			k, err := s.Expand(ctx, kv.Key)
			if err != nil {
				return err
			}
			v, err := s.Expand(ctx, kv.Value)
			if err != nil {
				return err
			}
			s.LLB = s.LLB.AddEnv(k, v)
			s.Image.Config.Env = addEnvSlice(s.Image.Config.Env, k, v)
			commitMsg.WriteString(" " + k + "=" + v)
		}
		s.CommitHistory(commitMsg.String(), false)
		return nil
	})
}

// EnvMap sets environment variables from a map in deterministic key order.
func EnvMap(m map[string]string) Instruction {
	keys := slices.Collect(maps.Keys(m))
	slices.Sort(keys)
	kvs := make([]KV, 0, len(keys))
	for _, k := range keys {
		kvs = append(kvs, KV{Key: k, Value: m[k]})
	}
	return Env(kvs...)
}

// UnsetEnv removes one or more environment variables and matching build args
// (Dockerfile ENV --unset).
func UnsetEnv(keys ...string) Instruction {
	return InstructionFunc(func(ctx context.Context, s *State) error {
		expanded := make([]string, 0, len(keys))
		for _, raw := range keys {
			k, err := s.Expand(ctx, raw)
			if err != nil {
				return err
			}
			if k == "" {
				return errors.New("ENV --unset names cannot be blank")
			}
			unsetEnvInState(s, k)
			expanded = append(expanded, k)
		}
		s.CommitHistory("ENV --unset "+strings.Join(expanded, " "), false)
		return nil
	})
}
