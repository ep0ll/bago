package bakego

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/moby/buildkit/client"
	"github.com/moby/buildkit/client/llb"
	gwclient "github.com/moby/buildkit/frontend/gateway/client"
	"github.com/tonistiigi/fsutil"
)

// BuildKitStageResolver implements StageResolver against a live BuildKit
// client using gateway subrequests:
//   - frontend.outline for inspecting Dockerfile or custom frontend outlines
//   - frontend.targets for listing targets/stages
//   - gateway Solve with target=<stage> for extracting a stage's llb.State
type BuildKitStageResolver struct {
	Client *client.Client
}

// NewBuildKitStageResolver constructs a StageResolver backed by a BuildKit client.
func NewBuildKitStageResolver(c *client.Client) *BuildKitStageResolver {
	return &BuildKitStageResolver{Client: c}
}

func (r *BuildKitStageResolver) solveOptForFrontend(fe *Frontend) (client.SolveOpt, error) {
	so := client.SolveOpt{
		Frontend:      "dockerfile.v0",
		FrontendAttrs: fe.BuildFrontendOpts(""),
	}
	if fe.Kind == "gateway" && fe.Source != "" {
		so.Frontend = "gateway.v0"
		so.FrontendAttrs["source"] = fe.Source
	}

	contextDir := "."
	if fe.Context != nil {
		if lc, ok := fe.Context.(localContext); ok && lc.Path != "" {
			contextDir = lc.Path
		} else {
			so.FrontendAttrs["context"] = fe.Context.String()
		}
	}

	absCtx, err := filepath.Abs(contextDir)
	if err != nil {
		return so, err
	}
	dfDir := absCtx
	if fe.Filename != "" && filepath.IsAbs(fe.Filename) {
		dfDir = filepath.Dir(fe.Filename)
		so.FrontendAttrs["filename"] = filepath.Base(fe.Filename)
	}

	ctxFS, err := fsutil.NewFS(absCtx)
	if err != nil {
		return so, fmt.Errorf("opening context dir %s: %w", absCtx, err)
	}
	dfFS, err := fsutil.NewFS(dfDir)
	if err != nil {
		return so, fmt.Errorf("opening dockerfile dir %s: %w", dfDir, err)
	}

	so.LocalMounts = map[string]fsutil.FS{
		"context":    ctxFS,
		"dockerfile": dfFS,
	}
	return so, nil
}

func (r *BuildKitStageResolver) solveFrontend(
	ctx context.Context,
	fe *Frontend,
	target, requestID string,
	onResult func(*gwclient.Result) error,
) error {
	if r == nil || r.Client == nil {
		return fmt.Errorf("BuildKitStageResolver: nil BuildKit client")
	}
	so, err := r.solveOptForFrontend(fe)
	if err != nil {
		return err
	}
	if target != "" {
		so.FrontendAttrs["target"] = target
	}
	if requestID != "" {
		so.FrontendAttrs["requestid"] = requestID
		so.FrontendAttrs["frontend.caps"] = "moby.buildkit.frontend.subrequests+forward"
	}

	_, err = r.Client.Build(ctx, so, "bago", func(ctx context.Context, c gwclient.Client) (*gwclient.Result, error) {
		res, err := c.Solve(ctx, gwclient.SolveRequest{
			Frontend:    so.Frontend,
			FrontendOpt: so.FrontendAttrs,
		})
		if err != nil {
			return nil, err
		}
		if err := onResult(res); err != nil {
			return nil, err
		}
		return res, nil
	}, nil)
	return err
}

// Outline queries BuildKit's `frontend.outline` subrequest for a Dockerfile or
// any gateway frontend.
func (r *BuildKitStageResolver) Outline(ctx context.Context, fe *Frontend, target string) (*Outline, error) {
	var raw map[string][]byte
	err := r.solveFrontend(ctx, fe, target, "frontend.outline", func(res *gwclient.Result) error {
		raw = res.Metadata
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("frontend.outline (%s): %w", fe.describe(), err)
	}
	return DecodeOutline(raw)
}

// ListTargets queries BuildKit's `frontend.targets` subrequest.
func (r *BuildKitStageResolver) ListTargets(ctx context.Context, fe *Frontend) ([]FrontendTarget, error) {
	var raw map[string][]byte
	err := r.solveFrontend(ctx, fe, "", "frontend.targets", func(res *gwclient.Result) error {
		raw = res.Metadata
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("frontend.targets (%s): %w", fe.describe(), err)
	}
	return DecodeTargets(raw)
}

// StageState solves the specified stage via BuildKit and returns its llb.State
// so downstream Go or raw LLB targets can build directly on top of it.
func (r *BuildKitStageResolver) StageState(ctx context.Context, stage *StageRef) (llb.State, error) {
	if stage == nil || stage.Frontend == nil {
		return llb.Scratch(), fmt.Errorf("BuildKitStageResolver: nil StageRef")
	}
	var outState llb.State
	err := r.solveFrontend(ctx, stage.Frontend, stage.Name, "", func(res *gwclient.Result) error {
		ref, err := res.SingleRef()
		if err != nil {
			return err
		}
		st, err := ref.ToState()
		if err != nil {
			return err
		}
		outState = st
		return nil
	})
	if err != nil {
		return llb.Scratch(), fmt.Errorf("resolving stage state %s: %w", stage.String(), err)
	}
	return outState, nil
}
