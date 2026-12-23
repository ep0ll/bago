package bakego

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	"github.com/moby/buildkit/client/llb"
	"github.com/moby/buildkit/solver/pb"
)

// Frontend represents a Dockerfile or any BuildKit gateway frontend
// (e.g., dockerfile.v0, custom gateway frontends, or language frontends)
// whose stages can be inspected via `frontend.outline` / `frontend.targets`
// or resolved into a BuildKit llb.State.
type Frontend struct {
	// Kind is "dockerfile" for standard Dockerfiles or "gateway" for custom frontends.
	Kind string
	// Source is the frontend image reference for gateway frontends (e.g., "docker/dockerfile:1").
	Source string
	// Filename is the Dockerfile or entrypoint file path relative to Context.
	Filename string
	// Context is the build context source backing this frontend.
	Context ContextSource
	// BuildArgs are passed as build-arg:<key> frontend options.
	BuildArgs map[string]string
	// Options are raw BuildKit frontend options (frontend.opt).
	Options map[string]string
}

// Dockerfile constructs a *Frontend backed by a Dockerfile.
func Dockerfile(filename string, opts ...FrontendOption) *Frontend {
	fe := &Frontend{
		Kind:      "dockerfile",
		Filename:  filename,
		Context:   LocalContext("."),
		BuildArgs: map[string]string{},
		Options:   map[string]string{},
	}
	for _, opt := range opts {
		opt(fe)
	}
	return fe
}

// CustomFrontend constructs a *Frontend backed by any BuildKit gateway frontend image.
func CustomFrontend(source, filename string, opts ...FrontendOption) *Frontend {
	fe := &Frontend{
		Kind:      "gateway",
		Source:    source,
		Filename:  filename,
		Context:   LocalContext("."),
		BuildArgs: map[string]string{},
		Options:   map[string]string{},
	}
	for _, opt := range opts {
		opt(fe)
	}
	return fe
}

// FrontendOption customizes a *Frontend.
type FrontendOption func(*Frontend)

func WithFrontendContext(src ContextSource) FrontendOption {
	return func(fe *Frontend) { fe.Context = src }
}

func WithFrontendArg(k, v string) FrontendOption {
	return func(fe *Frontend) {
		if fe.BuildArgs == nil {
			fe.BuildArgs = map[string]string{}
		}
		fe.BuildArgs[k] = v
	}
}

func WithFrontendOpt(k, v string) FrontendOption {
	return func(fe *Frontend) {
		if fe.Options == nil {
			fe.Options = map[string]string{}
		}
		fe.Options[k] = v
	}
}

// Stage returns a typed *StageRef pointing to a named stage inside this frontend.
func (fe *Frontend) Stage(name string) *StageRef {
	return &StageRef{
		Frontend: fe,
		Name:     name,
	}
}

// Outline queries the configured StageResolver for BuildKit's `frontend.outline`
// metadata of this Dockerfile or frontend.
func (fe *Frontend) Outline(c *Context, target string) (*Outline, error) {
	if c == nil || c.StageResolver == nil {
		return nil, fmt.Errorf("no StageResolver configured for frontend outline (%s)", fe.describe())
	}
	return c.StageResolver.Outline(c.Context, fe, target)
}

// ListTargets queries the configured StageResolver for BuildKit's `frontend.targets`
// metadata of this Dockerfile or frontend.
func (fe *Frontend) ListTargets(c *Context) ([]FrontendTarget, error) {
	if c == nil || c.StageResolver == nil {
		return nil, fmt.Errorf("no StageResolver configured for frontend targets (%s)", fe.describe())
	}
	return c.StageResolver.ListTargets(c.Context, fe)
}

func (fe *Frontend) describe() string {
	if fe.Source != "" {
		return fmt.Sprintf("%s:%s", fe.Source, fe.Filename)
	}
	return fe.Filename
}

// StageRef is a first-class Go reference to a single stage inside a Dockerfile
// or any BuildKit frontend. It can be:
//   - Inherited by a Target via target.InheritStage(stage)
//   - Used as a named build context via StageContext(stage)
//   - Resolved into a BuildKit llb.State via stage.State(ctx) so Go/LLB code
//     can layer Run/Copy/File operations directly on top of a Dockerfile stage!
type StageRef struct {
	Frontend *Frontend
	Name     string
}

func (s *StageRef) String() string {
	if s == nil || s.Frontend == nil {
		return ""
	}
	if s.Name == "" {
		return "stage://" + s.Frontend.describe()
	}
	return "stage://" + s.Frontend.describe() + "#" + s.Name
}

// State retrieves the BuildKit llb.State for this stage using the Context's StageResolver.
func (s *StageRef) State(c *Context) (llb.State, error) {
	if s == nil || s.Frontend == nil {
		return llb.Scratch(), fmt.Errorf("nil StageRef")
	}
	if c == nil || c.StageResolver == nil {
		return llb.Scratch(), fmt.Errorf("no StageResolver configured to fetch LLB for %s", s.String())
	}
	return c.StageResolver.StageState(c.Context, s)
}

// Outline represents the structured output of BuildKit's `frontend.outline` subrequest.
type Outline struct {
	Name        string            `json:"name,omitempty"`
	Description string            `json:"description,omitempty"`
	Args        []OutlineArg      `json:"args,omitempty"`
	Secrets     []OutlineSecret   `json:"secrets,omitempty"`
	SSH         []OutlineSSH      `json:"ssh,omitempty"`
	Sources     []*pb.SourceInfo  `json:"-"`
	Raw         map[string][]byte `json:"-"`
}

type OutlineArg struct {
	Name        string `json:"name"`
	Value       string `json:"value,omitempty"`
	Description string `json:"description,omitempty"`
}

type OutlineSecret struct {
	ID          string `json:"id"`
	Description string `json:"description,omitempty"`
	Optional    bool   `json:"optional,omitempty"`
}

type OutlineSSH struct {
	ID          string `json:"id"`
	Description string `json:"description,omitempty"`
	Optional    bool   `json:"optional,omitempty"`
}

// FrontendTarget represents a target/stage entry from BuildKit's `frontend.targets` subrequest.
type FrontendTarget struct {
	Name        string `json:"name"`
	Default     bool   `json:"default,omitempty"`
	Description string `json:"description,omitempty"`
}

// StageResolver abstracts BuildKit subrequest inspection (`frontend.outline`,
// `frontend.targets`) and stage-level LLB extraction for any frontend.
//
// In live builds, a BuildKit-backed resolver implements this interface using
// gateway solve requests with `requestid=frontend.outline`,
// `requestid=frontend.targets`, and `requestid=frontend.llb` (or target solve).
type StageResolver interface {
	Outline(ctx context.Context, fe *Frontend, target string) (*Outline, error)
	ListTargets(ctx context.Context, fe *Frontend) ([]FrontendTarget, error)
	StageState(ctx context.Context, stage *StageRef) (llb.State, error)
}

// DecodeOutline parses JSON outline metadata returned by a BuildKit frontend.
func DecodeOutline(raw map[string][]byte) (*Outline, error) {
	out := &Outline{Raw: raw}
	if data, ok := raw["result.json"]; ok {
		if err := json.Unmarshal(data, out); err != nil {
			return nil, fmt.Errorf("decoding frontend.outline result.json: %w", err)
		}
	}
	return out, nil
}

// DecodeTargets parses JSON target metadata returned by a BuildKit frontend.
func DecodeTargets(raw map[string][]byte) ([]FrontendTarget, error) {
	data, ok := raw["result.json"]
	if !ok {
		return nil, nil
	}
	var payload struct {
		Targets []FrontendTarget `json:"targets"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, fmt.Errorf("decoding frontend.targets result.json: %w", err)
	}
	return payload.Targets, nil
}

// BuildFrontendOpts produces BuildKit frontend options for any *Frontend.
func (fe *Frontend) BuildFrontendOpts(target string) map[string]string {
	opts := map[string]string{}
	maps.Copy(opts, fe.Options)
	if fe.Source != "" {
		opts["source"] = fe.Source
	}
	if fe.Filename != "" {
		opts["filename"] = fe.Filename
	}
	if target != "" {
		opts["target"] = target
	}
	for _, k := range slices.Sorted(maps.Keys(fe.BuildArgs)) {
		opts["build-arg:"+k] = fe.BuildArgs[k]
	}
	return opts
}
