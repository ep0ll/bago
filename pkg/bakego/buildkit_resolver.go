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

func (r *BuildKitStageResolver) solveOptForFrontend(fe *Frontend) (client.SolveOpt, string, error) {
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
		return so, "", err
	}
	dfDir := absCtx
	if fe.Filename != "" && filepath.IsAbs(fe.Filename) {
		dfDir = filepath.Dir(fe.Filename)
		so.FrontendAttrs["filename"] = filepath.Base(fe.Filename)
	}

	ctxFS, err := fsutil.NewFS(absCtx)
	if err != nil {
		return so, "", fmt.Errorf("opening context dir %s: %w", absCtx, err)
	}
	dfFS, err := fsutil.NewFS(dfDir)
	if err != nil {
		return so, "", fmt.Errorf("opening dockerfile dir %s: %w", dfDir, err)
	}

	so.LocalMounts = map[string]fsutil.FS{
		"context":    ctxFS,
		"dockerfile": dfFS,
	}
	return so, absCtx, nil
}

// Outline queries BuildKit's `frontend.outline` subrequest for a Dockerfile or
// any gateway frontend.
func (r *BuildKitStageResolver) Outline(ctx context.Context, fe *Frontend, target string) (*Outline, error) {
	if r == nil || r.Client == nil {
		return nil, fmt.Errorf("BuildKitStageResolver: nil BuildKit client")
	}
	so, _, err := r.solveOptForFrontend(fe)
	if err != nil {
		return nil, err
	}
	if target != "" {
		so.FrontendAttrs["target"] = target
	}
	so.FrontendAttrs["requestid"] = "frontend.outline"
	so.FrontendAttrs["frontend.caps"] = "moby.buildkit.frontend.subrequests+forward"

	var raw map[string][]byte
	_, err = r.Client.Build(ctx, so, "bago", func(ctx context.Context, c gwclient.Client) (*gwclient.Result, error) {
		res, err := c.Solve(ctx, gwclient.SolveRequest{
			Frontend:    so.Frontend,
			FrontendOpt: so.FrontendAttrs,
		})
		if err != nil {
			return nil, err
		}
		raw = res.Metadata
		return res, nil
	}, nil)
	if err != nil {
		return nil, fmt.Errorf("frontend.outline (%s): %w", fe.describe(), err)
	}
	return DecodeOutline(raw)
}

// ListTargets queries BuildKit's `frontend.targets` subrequest.
func (r *BuildKitStageResolver) ListTargets(ctx context.Context, fe *Frontend) ([]FrontendTarget, error) {
	if r == nil || r.Client == nil {
		return nil, fmt.Errorf("BuildKitStageResolver: nil BuildKit client")
	}
	so, _, err := r.solveOptForFrontend(fe)
	if err != nil {
		return nil, err
	}
	so.FrontendAttrs["requestid"] = "frontend.targets"
	so.FrontendAttrs["frontend.caps"] = "moby.buildkit.frontend.subrequests+forward"

	var raw map[string][]byte
	_, err = r.Client.Build(ctx, so, "bago", func(ctx context.Context, c gwclient.Client) (*gwclient.Result, error) {
		res, err := c.Solve(ctx, gwclient.SolveRequest{
			Frontend:    so.Frontend,
			FrontendOpt: so.FrontendAttrs,
		})
		if err != nil {
			return nil, err
		}
		raw = res.Metadata
		return res, nil
	}, nil)
	if err != nil {
		return nil, fmt.Errorf("frontend.targets (%s): %w", fe.describe(), err)
	}
	return DecodeTargets(raw)
}

// StageState solves the specified stage via BuildKit and returns its llb.State
// so downstream Go, Lumet, or raw LLB targets can build directly on top of it.
func (r *BuildKitStageResolver) StageState(ctx context.Context, stage *StageRef) (llb.State, error) {
	if r == nil || r.Client == nil {
		return llb.Scratch(), fmt.Errorf("BuildKitStageResolver: nil BuildKit client")
	}
	if stage == nil || stage.Frontend == nil {
		return llb.Scratch(), fmt.Errorf("BuildKitStageResolver: nil StageRef")
	}
	so, _, err := r.solveOptForFrontend(stage.Frontend)
	if err != nil {
		return llb.Scratch(), err
	}
	if stage.Name != "" {
		so.FrontendAttrs["target"] = stage.Name
	}

	var outState llb.State
	_, err = r.Client.Build(ctx, so, "bago", func(ctx context.Context, c gwclient.Client) (*gwclient.Result, error) {
		res, err := c.Solve(ctx, gwclient.SolveRequest{
			Frontend:    so.Frontend,
			FrontendOpt: so.FrontendAttrs,
		})
		if err != nil {
			return nil, err
		}
		ref, err := res.SingleRef()
		if err != nil {
			return nil, err
		}
		st, err := ref.ToState()
		if err != nil {
			return nil, err
		}
		outState = st
		return res, nil
	}, nil)
	if err != nil {
		return llb.Scratch(), fmt.Errorf("resolving stage state %s: %w", stage.String(), err)
	}
	return outState, nil
}
