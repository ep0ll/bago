// Package bakego provides a programmable, object-oriented Go API for BuildKit
// and docker buildx bake. Instead of HCL strings or name-based references,
// targets, groups, inheritance, linked contexts, outputs, caches, and
// BuildKit frontend stages are first-class Go values and pointers.
package bakego

import (
	"context"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/moby/buildkit/client/llb"
	ocispecs "github.com/opencontainers/image-spec/specs-go/v1"
)

// Context carries runtime state (CLI flags, variables, BuildKit frontend stage
// resolver, and registered targets/groups) into a Go bake program.
type Context struct {
	context.Context

	Vars          map[string]string
	Defaults      map[string]string
	Builder       string
	StageResolver StageResolver

	Groups  []*Group
	Targets []*Target
}

// NewContext creates an initialized programmable bake Context.
func NewContext(ctx context.Context) *Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return &Context{
		Context:  ctx,
		Vars:     map[string]string{},
		Defaults: map[string]string{},
	}
}

// Var returns the value of name checking Vars, then Defaults, then fallback.
func (c *Context) Var(name, fallback string) string {
	if c.Vars != nil {
		if v, ok := c.Vars[name]; ok {
			return v
		}
	}
	if c.Defaults != nil {
		if v, ok := c.Defaults[name]; ok {
			return v
		}
	}
	return fallback
}

// SetVar registers a default value for name and returns the effective value.
func (c *Context) SetVar(name, defaultValue string) string {
	if c.Defaults == nil {
		c.Defaults = map[string]string{}
	}
	if _, ok := c.Defaults[name]; !ok {
		c.Defaults[name] = defaultValue
	}
	return c.Var(name, defaultValue)
}

// Bool parses a boolean variable with a fallback default.
func (c *Context) Bool(name string, fallback bool) bool {
	raw := c.Var(name, "")
	if raw == "" {
		return fallback
	}
	b, err := strconv.ParseBool(raw)
	if err != nil {
		return fallback
	}
	return b
}

// Int parses an integer variable with a fallback default.
func (c *Context) Int(name string, fallback int) int {
	raw := c.Var(name, "")
	if raw == "" {
		return fallback
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return fallback
	}
	return n
}

// List splits a comma-separated variable into trimmed non-empty strings.
func (c *Context) List(name string, fallback ...string) []string {
	raw := c.Var(name, "")
	if raw == "" {
		return slices.Clone(fallback)
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return slices.Clone(fallback)
	}
	return out
}

// GetTarget returns the registered target with name, or nil if not found.
func (c *Context) GetTarget(name string) *Target {
	for _, t := range c.Targets {
		if t.Name == name {
			return t
		}
	}
	return nil
}

// GetGroup returns the registered group with name, or nil if not found.
func (c *Context) GetGroup(name string) *Group {
	for _, g := range c.Groups {
		if g.Name == name {
			return g
		}
	}
	return nil
}

// DeleteTarget removes a target by name and returns true if it existed.
func (c *Context) DeleteTarget(name string) bool {
	for i, t := range c.Targets {
		if t.Name == name {
			c.Targets = slices.Delete(c.Targets, i, i+1)
			return true
		}
	}
	return false
}

// DeleteGroup removes a group by name and returns true if it existed.
func (c *Context) DeleteGroup(name string) bool {
	for i, g := range c.Groups {
		if g.Name == name {
			c.Groups = slices.Delete(c.Groups, i, i+1)
			return true
		}
	}
	return false
}

// Target creates, registers, and returns a new *Target.
func (c *Context) Target(name string) *Target {
	if t := c.GetTarget(name); t != nil {
		return t
	}
	t := NewTarget(name)
	c.Targets = append(c.Targets, t)
	return t
}

// AddTarget registers (or replaces by name) a Target pointer.
func (c *Context) AddTarget(t *Target) *Target {
	if t == nil {
		return nil
	}
	for i, existing := range c.Targets {
		if existing.Name == t.Name {
			c.Targets[i] = t
			return t
		}
	}
	c.Targets = append(c.Targets, t)
	return t
}

// Group creates, registers, and returns a typed *Group referencing *Target values.
func (c *Context) Group(name string, targets ...*Target) *Group {
	if g := c.GetGroup(name); g != nil {
		for _, t := range targets {
			g.Add(t)
		}
		return g
	}
	g := &Group{Name: name}
	for _, t := range targets {
		g.Add(t)
	}
	c.Groups = append(c.Groups, g)
	return g
}

// Default is shorthand for defining the "default" group with *Target pointers.
func (c *Context) Default(targets ...*Target) *Group {
	return c.Group("default", targets...)
}

var activeContext *Context

// SetActiveContext sets the active *Context used by interpreted Go bake files.
// It returns a restore function so callers can defer cleanup.
func SetActiveContext(c *Context) func() {
	prev := activeContext
	activeContext = c
	return func() { activeContext = prev }
}

// Active returns the currently active *Context (creating a fresh one if unset).
func Active() *Context {
	if activeContext == nil {
		activeContext = NewContext(context.Background())
	}
	return activeContext
}

// Matrix expands a cartesian product over axes and registers each returned *Target.
func (c *Context) Matrix(axes map[string][]string, fn func(combo map[string]string) *Target) []*Target {
	keys := slices.Sorted(maps.Keys(axes))
	combos := []map[string]string{{}}
	for _, k := range keys {
		vals := axes[k]
		next := make([]map[string]string, 0, len(combos)*len(vals))
		for _, base := range combos {
			for _, v := range vals {
				cp := maps.Clone(base)
				cp[k] = v
				next = append(next, cp)
			}
		}
		combos = next
	}

	out := make([]*Target, 0, len(combos))
	for _, combo := range combos {
		if t := fn(combo); t != nil {
			c.AddTarget(t)
			out = append(out, t)
		}
	}
	return out
}

// Merge overlays another Context's groups, targets, and vars onto c.
func (c *Context) Merge(other *Context) {
	if other == nil {
		return
	}
	for _, g := range other.Groups {
		existing := c.Group(g.Name, g.Targets...)
		if g.Description != "" {
			existing.Description = g.Description
		}
		for _, sub := range g.Groups {
			if !slices.Contains(existing.Groups, sub) {
				existing.Groups = append(existing.Groups, sub)
			}
		}
	}
	for _, t := range other.Targets {
		c.AddTarget(t)
	}
	if other.Vars != nil {
		if c.Vars == nil {
			c.Vars = map[string]string{}
		}
		maps.Copy(c.Vars, other.Vars)
	}
}

// Group holds typed pointers to targets and nested sub-groups.
type Group struct {
	Name        string
	Description string
	Targets     []*Target
	Groups      []*Group
}

// Add appends unique targets to the group.
func (g *Group) Add(targets ...*Target) *Group {
	for _, t := range targets {
		if t == nil {
			continue
		}
		if !slices.ContainsFunc(g.Targets, func(e *Target) bool { return e.Name == t.Name }) {
			g.Targets = append(g.Targets, t)
		}
	}
	return g
}

// AddGroups appends unique nested groups.
func (g *Group) AddGroups(groups ...*Group) *Group {
	for _, sub := range groups {
		if sub == nil {
			continue
		}
		if !slices.ContainsFunc(g.Groups, func(e *Group) bool { return e.Name == sub.Name }) {
			g.Groups = append(g.Groups, sub)
		}
	}
	return g
}

// WithDescription sets the group description.
func (g *Group) WithDescription(desc string) *Group {
	g.Description = desc
	return g
}

// Target is a strongly typed build target supporting:
//   - Pointer-based inheritance (Inherits []*Target)
//   - Frontend stage inheritance (BaseStage *StageRef)
//   - Typed named contexts (Contexts map[string]ContextSource)
//   - Standard Dockerfile builds (Frontend *Frontend, Stage string, Dockerfile string)
//   - Direct BuildKit LLB builds (State *llb.State, LLB func(*Context) (llb.State, error))
type Target struct {
	Name        string
	Description string

	// Pointer-based composition instead of string target names.
	Inherits  []*Target
	BaseStage *StageRef

	// Source frontend (Dockerfile or any BuildKit gateway frontend) and optional stage.
	Frontend         *Frontend
	Stage            string
	Context          ContextSource
	Contexts         map[string]ContextSource
	Dockerfile       string
	DockerfileInline string

	// Build options as typed Go values.
	Args          map[string]string
	Labels        map[string]string
	Tags          []string
	Platforms     []ocispecs.Platform
	Outputs       []Output
	CacheFrom     []Cache
	CacheTo       []Cache
	Secrets       []Secret
	SSH           []SSH
	Attest        []Attest
	Policy        []Policy
	Annotations   []string
	Pull          *bool
	NoCache       *bool
	NoCacheFilter []string
	NetworkMode   string
	ShmSize       string
	Ulimits       []string
	Resources     *Resources
	Call          string
	Entitlements  []string
	ExtraHosts    map[string]string

	// Direct BuildKit LLB graph support.
	State *llb.State
	LLB   func(c *Context) (llb.State, error)
}

// NewTarget creates a Target with initialized maps.
func NewTarget(name string) *Target {
	return &Target{
		Name:       name,
		Contexts:   map[string]ContextSource{},
		Args:       map[string]string{},
		Labels:     map[string]string{},
		ExtraHosts: map[string]string{},
	}
}

// Clone returns a deep copy of the target for safe Go-level branching.
func (t *Target) Clone(name string) *Target {
	cp := *t
	cp.Name = name
	cp.Inherits = slices.Clone(t.Inherits)
	cp.Contexts = maps.Clone(t.Contexts)
	cp.Args = maps.Clone(t.Args)
	cp.Labels = maps.Clone(t.Labels)
	cp.Tags = slices.Clone(t.Tags)
	cp.Platforms = slices.Clone(t.Platforms)
	cp.Outputs = slices.Clone(t.Outputs)
	cp.CacheFrom = slices.Clone(t.CacheFrom)
	cp.CacheTo = slices.Clone(t.CacheTo)
	cp.Secrets = slices.Clone(t.Secrets)
	cp.SSH = slices.Clone(t.SSH)
	cp.Attest = slices.Clone(t.Attest)
	cp.Policy = slices.Clone(t.Policy)
	cp.Annotations = slices.Clone(t.Annotations)
	cp.NoCacheFilter = slices.Clone(t.NoCacheFilter)
	cp.Ulimits = slices.Clone(t.Ulimits)
	cp.Entitlements = slices.Clone(t.Entitlements)
	cp.ExtraHosts = maps.Clone(t.ExtraHosts)
	if t.Pull != nil {
		v := *t.Pull
		cp.Pull = &v
	}
	if t.NoCache != nil {
		v := *t.NoCache
		cp.NoCache = &v
	}
	if t.Resources != nil {
		r := *t.Resources
		cp.Resources = &r
	}
	return &cp
}

// Fluent builders for clean Go ergonomics.

func (t *Target) WithDescription(d string) *Target { t.Description = d; return t }

// Inherit links one or more parent *Target objects for pointer-based inheritance.
func (t *Target) Inherit(parents ...*Target) *Target {
	for _, p := range parents {
		if p != nil && !slices.Contains(t.Inherits, p) {
			t.Inherits = append(t.Inherits, p)
		}
	}
	return t
}

// InheritStage inherits from a specific stage of a Dockerfile or any BuildKit frontend.
func (t *Target) InheritStage(stage *StageRef) *Target {
	t.BaseStage = stage
	if stage != nil && stage.Frontend != nil {
		if t.Frontend == nil {
			t.Frontend = stage.Frontend
		}
		if t.Stage == "" {
			t.Stage = stage.Name
		}
	}
	return t
}

func (t *Target) FromFrontend(fe *Frontend, stage string) *Target {
	t.Frontend = fe
	t.Stage = stage
	return t
}

func (t *Target) WithContext(src ContextSource) *Target { t.Context = src; return t }

func (t *Target) WithNamedContext(name string, src ContextSource) *Target {
	if t.Contexts == nil {
		t.Contexts = map[string]ContextSource{}
	}
	t.Contexts[name] = src
	return t
}

func (t *Target) WithDockerfile(path string) *Target { t.Dockerfile = path; return t }

func (t *Target) WithDockerfileInline(content string) *Target {
	t.DockerfileInline = content
	return t
}

func (t *Target) WithArg(k, v string) *Target {
	if t.Args == nil {
		t.Args = map[string]string{}
	}
	t.Args[k] = v
	return t
}

func (t *Target) WithLabel(k, v string) *Target {
	if t.Labels == nil {
		t.Labels = map[string]string{}
	}
	t.Labels[k] = v
	return t
}

func (t *Target) WithTag(tags ...string) *Target {
	t.Tags = append(t.Tags, tags...)
	return t
}

// WithPlatform appends BuildKit LLB platform constraints (such as llb.LinuxAmd64,
// llb.LinuxArm64, or llb.Platform(p)) to the target.
func (t *Target) WithPlatform(ps ...llb.ConstraintsOpt) *Target {
	for _, opt := range ps {
		if opt == nil {
			continue
		}
		var c llb.Constraints
		opt.SetConstraintsOption(&c)
		if c.Platform != nil {
			t.Platforms = append(t.Platforms, *c.Platform)
		}
	}
	return t
}

func (t *Target) WithOutput(outputs ...Output) *Target {
	t.Outputs = append(t.Outputs, outputs...)
	return t
}

func (t *Target) WithCacheFrom(entries ...Cache) *Target {
	t.CacheFrom = append(t.CacheFrom, entries...)
	return t
}

func (t *Target) WithCacheTo(entries ...Cache) *Target {
	t.CacheTo = append(t.CacheTo, entries...)
	return t
}

func (t *Target) WithSecret(secrets ...Secret) *Target {
	t.Secrets = append(t.Secrets, secrets...)
	return t
}

func (t *Target) WithSSH(keys ...SSH) *Target {
	t.SSH = append(t.SSH, keys...)
	return t
}

func (t *Target) WithAttest(atts ...Attest) *Target {
	t.Attest = append(t.Attest, atts...)
	return t
}

func (t *Target) WithPolicy(policies ...Policy) *Target {
	t.Policy = append(t.Policy, policies...)
	return t
}

func (t *Target) WithPull(v bool) *Target    { t.Pull = &v; return t }
func (t *Target) WithNoCache(v bool) *Target { t.NoCache = &v; return t }
func (t *Target) WithCall(call string) *Target { t.Call = call; return t }
func (t *Target) WithAllow(ents ...string) *Target {
	t.Entitlements = append(t.Entitlements, ents...)
	return t
}

// WithLLB defines this target using a direct BuildKit LLB builder function.
func (t *Target) WithLLB(fn func(c *Context) (llb.State, error)) *Target {
	t.LLB = fn
	return t
}

// WithState attaches a pre-built BuildKit llb.State directly.
func (t *Target) WithState(st llb.State) *Target {
	s := st
	t.State = &s
	return t
}

// ContextSource represents a typed build context (local dir, git repo, image,
// linked *Target, BuildKit frontend *StageRef, or direct llb.State).
type ContextSource interface {
	contextSourceKind() string
	String() string
}

type localContext struct{ Path string }
type gitContext struct{ URL string }
type httpContext struct{ URL string }
type imageContext struct{ Ref string }
type targetContext struct{ Target *Target }
type stageContext struct{ Stage *StageRef }
type llbContext struct{ State llb.State }

func (c localContext) contextSourceKind() string  { return "local" }
func (c localContext) String() string             { return c.Path }
func (c gitContext) contextSourceKind() string    { return "git" }
func (c gitContext) String() string               { return c.URL }
func (c httpContext) contextSourceKind() string   { return "http" }
func (c httpContext) String() string              { return c.URL }
func (c imageContext) contextSourceKind() string  { return "image" }
func (c imageContext) String() string             { return "docker-image://" + c.Ref }
func (c targetContext) contextSourceKind() string { return "target" }
func (c targetContext) String() string {
	if c.Target == nil {
		return ""
	}
	return "target:" + c.Target.Name
}
func (c stageContext) contextSourceKind() string { return "stage" }
func (c stageContext) String() string {
	if c.Stage == nil {
		return ""
	}
	return c.Stage.String()
}
func (c llbContext) contextSourceKind() string { return "llb" }
func (c llbContext) String() string            { return "llb://inline" }

// Typed context constructors.
func LocalContext(path string) ContextSource     { return localContext{Path: path} }
func GitContext(url string) ContextSource        { return gitContext{URL: url} }
func HTTPContext(url string) ContextSource       { return httpContext{URL: url} }
func ImageContext(ref string) ContextSource      { return imageContext{Ref: ref} }
func TargetContext(t *Target) ContextSource      { return targetContext{Target: t} }
func StageContext(s *StageRef) ContextSource     { return stageContext{Stage: s} }
func LLBContext(st llb.State) ContextSource      { return llbContext{State: st} }

func formatKV(prefix []string, attrs map[string]string) string {
	parts := make([]string, 0, len(prefix)+len(attrs))
	parts = append(parts, prefix...)
	for _, k := range slices.Sorted(maps.Keys(attrs)) {
		parts = append(parts, k+"="+attrs[k])
	}
	return strings.Join(parts, ",")
}

// Output represents a typed BuildKit exporter configuration.
type Output struct {
	Type        string
	Destination string
	Attrs       map[string]string
}

func (o Output) String() string {
	prefix := []string{"type=" + o.Type}
	if o.Destination != "" {
		prefix = append(prefix, "dest="+o.Destination)
	}
	return formatKV(prefix, o.Attrs)
}

func OutputDocker() Output          { return Output{Type: "docker"} }
func OutputRegistry() Output        { return Output{Type: "registry"} }
func OutputCacheOnly() Output       { return Output{Type: "cacheonly"} }
func OutputLocal(dest string) Output { return Output{Type: "local", Destination: dest} }
func OutputOCI(dest string) Output   { return Output{Type: "oci", Destination: dest} }
func OutputTar(dest string) Output   { return Output{Type: "tar", Destination: dest} }
func OutputImage(push bool, attrs map[string]string) Output {
	m := maps.Clone(attrs)
	if m == nil {
		m = map[string]string{}
	}
	m["push"] = strconv.FormatBool(push)
	return Output{Type: "image", Attrs: m}
}

// Cache represents a typed cache-from or cache-to entry.
type Cache struct {
	Type  string
	Attrs map[string]string
}

func (c Cache) String() string {
	return formatKV([]string{"type=" + c.Type}, c.Attrs)
}

func CacheRegistry(ref, mode string) Cache {
	attrs := map[string]string{"ref": ref}
	if mode != "" {
		attrs["mode"] = mode
	}
	return Cache{Type: "registry", Attrs: attrs}
}

func CacheLocal(path, mode string) Cache {
	attrs := map[string]string{"dest": path}
	if mode != "" {
		attrs["mode"] = mode
	}
	return Cache{Type: "local", Attrs: attrs}
}

func CacheGHA(scope, mode string) Cache {
	attrs := map[string]string{}
	if scope != "" {
		attrs["scope"] = scope
	}
	if mode != "" {
		attrs["mode"] = mode
	}
	return Cache{Type: "gha", Attrs: attrs}
}

// Secret represents a typed BuildKit build secret.
type Secret struct {
	ID       string
	Env      string
	FilePath string
}

func (s Secret) String() string {
	parts := []string{"id=" + s.ID}
	if s.Env != "" {
		parts = append(parts, "env="+s.Env)
	}
	if s.FilePath != "" {
		parts = append(parts, "src="+s.FilePath)
	}
	return strings.Join(parts, ",")
}

func SecretEnv(id, envVar string) Secret { return Secret{ID: id, Env: envVar} }
func SecretFile(id, path string) Secret  { return Secret{ID: id, FilePath: path} }

// SSH represents a typed SSH agent forwarding entry.
type SSH struct {
	ID    string
	Paths []string
}

func (s SSH) String() string {
	if len(s.Paths) == 0 {
		return s.ID
	}
	return s.ID + "=" + strings.Join(s.Paths, ",")
}

func SSHDefault() SSH                 { return SSH{ID: "default"} }
func SSHKey(id string, paths ...string) SSH { return SSH{ID: id, Paths: paths} }

// Attest represents a typed provenance or SBOM attestation.
type Attest struct {
	Type  string
	Attrs map[string]string
}

func (a Attest) String() string {
	return formatKV([]string{"type=" + a.Type}, a.Attrs)
}

func AttestSBOM(generator string) Attest {
	attrs := map[string]string{}
	if generator != "" {
		attrs["generator"] = generator
	}
	return Attest{Type: "sbom", Attrs: attrs}
}

func AttestProvenance(mode string) Attest {
	attrs := map[string]string{}
	if mode != "" {
		attrs["mode"] = mode
	}
	return Attest{Type: "provenance", Attrs: attrs}
}

// Policy represents a typed BuildKit policy configuration.
type Policy struct {
	Files    []string
	Disabled bool
	Strict   *bool
	LogLevel string
}

func (p Policy) String() string {
	var parts []string
	if p.Disabled {
		parts = append(parts, "disabled=true")
	}
	if p.Strict != nil {
		parts = append(parts, "strict="+strconv.FormatBool(*p.Strict))
	}
	if p.LogLevel != "" {
		parts = append(parts, "log-level="+p.LogLevel)
	}
	for _, f := range p.Files {
		parts = append(parts, "filename="+f)
	}
	return strings.Join(parts, ",")
}

// Resources configures step-level cgroup resource limits.
type Resources struct {
	Memory     string
	MemorySwap string
	CPUShares  int64
	CPUPeriod  int64
	CPUQuota   int64
	CPUSetCPUs string
	CPUSetMems string
}
