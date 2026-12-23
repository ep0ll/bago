package instructions

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/moby/buildkit/client/llb"
	"github.com/moby/buildkit/client/llb/sourceresolver"
	"github.com/moby/buildkit/solver/pb"
	"github.com/pkg/errors"
)

// ResolveSourceDateEpoch resolves SOURCE_DATE_EPOCH from "context" or a named
// stage when GatewayClient is optionally bound on State. If GatewayClient is
// nil, or SOURCE_DATE_EPOCH is empty or already a Unix timestamp, this is a no-op.
func (s *State) ResolveSourceDateEpoch(ctx context.Context) error {
	if s.GatewayClient == nil || s.Epoch != nil {
		return nil
	}
	val, ok := s.BuildArgs["SOURCE_DATE_EPOCH"]
	if !ok || val == "" {
		if gv, gok := s.GlobalArgs.Get("SOURCE_DATE_EPOCH"); gok {
			val = gv
		}
	}
	if val == "" {
		return nil
	}
	if sec, err := strconv.ParseInt(val, 10, 64); err == nil {
		t := time.Unix(sec, 0).UTC()
		s.Epoch = &t
		return nil
	}

	var targetState llb.State
	if strings.EqualFold(val, "context") {
		targetState = s.BuildContext
	} else if st, ok := s.Stage(val); ok {
		targetState = st.LLB
	} else {
		return errors.Errorf("invalid SOURCE_DATE_EPOCH value %q: expected unix timestamp, \"context\", or stage name", val)
	}

	def, err := targetState.Marshal(ctx)
	if err != nil {
		return err
	}

	var latest *time.Time
	for _, dt := range def.Def {
		var op pb.Op
		if err := op.UnmarshalVT(dt); err != nil {
			continue
		}
		srcOp := op.GetSource()
		if srcOp == nil {
			continue
		}
		md, err := s.GatewayClient.ResolveSourceMetadata(ctx, srcOp, sourceresolver.Opt{
			LogName: "[internal] resolving SOURCE_DATE_EPOCH metadata",
		})
		if err != nil {
			continue
		}
		if tm, ok := epochFromSourceMetadata(md); ok {
			if latest == nil || tm.After(*latest) {
				t := tm
				latest = &t
			}
		}
	}

	if latest != nil {
		s.Epoch = latest
	}
	return nil
}

func epochFromSourceMetadata(md *sourceresolver.MetaResponse) (time.Time, bool) {
	if md == nil {
		return time.Time{}, false
	}
	if md.HTTP != nil && md.HTTP.LastModified != nil {
		return md.HTTP.LastModified.UTC(), true
	}
	return time.Time{}, false
}
