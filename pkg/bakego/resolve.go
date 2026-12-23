package bakego

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"slices"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/containerd/platforms"
	"github.com/docker/buildx/bake"
	"github.com/docker/buildx/build"
	"github.com/docker/buildx/builder"
	"github.com/docker/buildx/util/buildflags"
	"github.com/docker/buildx/util/confutil"
	"github.com/docker/buildx/util/dockerutil"
	"github.com/docker/buildx/util/dockerutil/dockerconfig"
	"github.com/docker/buildx/util/progress"
	"github.com/docker/cli/cli/command"
	"github.com/docker/cli/cli/flags"
	"github.com/moby/buildkit/client/llb"
	"github.com/moby/buildkit/session/auth/authprovider"
	"github.com/moby/buildkit/util/progress/progressui"
	"github.com/spf13/cobra"
)

// DefaultLLBDockerfile is synthesized for pure LLB targets that don't specify
// a Dockerfile, allowing docker/buildx's build.Build to execute them directly
// from Inputs.ContextState.
const DefaultLLBDockerfile = "FROM scratch\nCOPY . /\n"

// ResolvedResult holds the resolved Go targets, converted buildx bake objects,
// evaluated LLB states, and metadata about inherited frontend stages.
type ResolvedResult struct {
	Targets        map[string]*bake.Target
	Groups         map[string]*bake.Group
	LLBStates      map[string]llb.State
	StageRefs      map[string]*StageRef
	SourceTargets  map[string]*Target
	NamedLLBInputs map[string]map[string]llb.State
}

// Resolve resolves target/group names (or defaults to "default"), expands
// pointer-based target inheritance, links ContextSource dependencies, evaluates
// LLB hooks and StageRef states, and applies CLI overrides (--set, --load, etc.).
func (c *Context) Resolve(requested, overrides []string, ent *bake.EntitlementConf) (*ResolvedResult, error) {
	if len(requested) == 0 {
		requested = []string{"default"}
	}
	if ent == nil {
		ent = &bake.EntitlementConf{}
	}

	// Build lookup maps for groups and targets.
	groupByName := map[string]*Group{}
	for _, g := range c.Groups {
		groupByName[g.Name] = g
	}
	targetByName := map[string]*Target{}
	for _, t := range c.Targets {
		targetByName[t.Name] = t
	}

	// Expand glob patterns against groups and targets.
	var expanded []string
	for _, pat := range requested {
		matched := matchNames(groupByName, targetByName, pat)
		if len(matched) == 0 {
			return nil, fmt.Errorf("could not find any target matching %q", pat)
		}
		expanded = append(expanded, matched...)
	}
	expanded = dedupStrings(expanded)

	// Flatten groups into concrete *Target pointers.
	resolvedGroups := map[string]*bake.Group{}
	neededTargets := map[string]*Target{}

	var visitGroup func(name string, seen map[string]bool) []*Target
	visitGroup = func(name string, seen map[string]bool) []*Target {
		if seen[name] {
			return nil
		}
		seen[name] = true
		g, ok := groupByName[name]
		if !ok {
			if t, exists := targetByName[name]; exists {
				return []*Target{t}
			}
			return nil
		}
		bg := &bake.Group{Name: g.Name, Description: g.Description}
		var out []*Target
		for _, t := range g.Targets {
			if t != nil {
				out = append(out, t)
				bg.Targets = append(bg.Targets, t.Name)
			}
		}
		for _, sub := range g.Groups {
			if sub == nil {
				continue
			}
			bg.Targets = append(bg.Targets, sub.Name)
			out = append(out, visitGroup(sub.Name, seen)...)
		}
		bg.Targets = dedupStrings(bg.Targets)
		resolvedGroups[g.Name] = bg
		return out
	}

	for _, name := range expanded {
		ts := visitGroup(name, map[string]bool{})
		if len(ts) == 0 {
			return nil, fmt.Errorf("failed to find target %q", name)
		}
		for _, t := range ts {
			neededTargets[t.Name] = t
		}
	}

	// Discover linked *Target dependencies referenced via ContextSource.
	var visitDeps func(t *Target, stack []string) error
	visitDeps = func(t *Target, stack []string) error {
		stack = append(stack, t.Name)
		for _, src := range t.Contexts {
			tc, ok := src.(targetContext)
			if !ok || tc.Target == nil {
				continue
			}
			dep := tc.Target
			if dep.Name == t.Name {
				return fmt.Errorf("target %s cannot link to itself", dep.Name)
			}
			if slices.Contains(stack, dep.Name) {
				return fmt.Errorf("infinite loop from %s to %s", t.Name, dep.Name)
			}
			neededTargets[dep.Name] = dep
			if err := visitDeps(dep, stack); err != nil {
				return err
			}
		}
		return nil
	}
	for _, name := range slices.Sorted(maps.Keys(neededTargets)) {
		if err := visitDeps(neededTargets[name], nil); err != nil {
			return nil, err
		}
	}

	// Synthesize default group when specific non-default targets were requested.
	for _, name := range expanded {
		if _, ok := resolvedGroups["default"]; ok && name == "default" {
			continue
		}
		if _, ok := resolvedGroups["default"]; !ok {
			resolvedGroups["default"] = &bake.Group{Name: "default"}
		}
		resolvedGroups["default"].Targets = append(resolvedGroups["default"].Targets, name)
	}
	if g, ok := resolvedGroups["default"]; ok {
		g.Targets = dedupStrings(g.Targets)
		sort.Strings(g.Targets)
	}

	// Flatten pointer-based inheritance into *bake.Target objects.
	bakeTargets := map[string]*bake.Target{}
	llbStates := map[string]llb.State{}
	stageRefs := map[string]*StageRef{}
	namedLLB := map[string]map[string]llb.State{}

	// Build temporary bake.Config only for CLI override parsing.
	tmpCfg := &bake.Config{}
	for name := range neededTargets {
		tmpCfg.Targets = append(tmpCfg.Targets, &bake.Target{Name: name})
	}
	ovrMap, err := parseOverrides(tmpCfg, overrides)
	if err != nil {
		return nil, err
	}

	for name, t := range neededTargets {
		flat := flattenTarget(t)
		bt, err := flat.toBakeTarget()
		if err != nil {
			return nil, fmt.Errorf("target %q: %w", name, err)
		}
		if err := bt.AddOverrides(ovrMap[name], ent); err != nil {
			return nil, fmt.Errorf("target %q: %w", name, err)
		}
		if bt.Context == nil {
			dot := "."
			bt.Context = &dot
		}
		if bt.Dockerfile == nil || *bt.Dockerfile == "" {
			df := "Dockerfile"
			bt.Dockerfile = &df
		}
		bakeTargets[name] = bt

		if flat.BaseStage != nil {
			stageRefs[name] = flat.BaseStage
		}

		// Evaluate direct LLB state (or InheritStage LLB when no Dockerfile override).
		switch {
		case flat.LLB != nil:
			st, err := flat.LLB(c)
			if err != nil {
				return nil, fmt.Errorf("target %q: evaluating LLB: %w", name, err)
			}
			llbStates[name] = st
		case flat.State != nil:
			llbStates[name] = *flat.State
		case flat.BaseStage != nil && c.StageResolver != nil:
			st, err := flat.BaseStage.State(c)
			if err != nil {
				return nil, fmt.Errorf("target %q: resolving base stage %s: %w", name, flat.BaseStage.String(), err)
			}
			llbStates[name] = st
		}

		// Capture inline LLB or StageRef named contexts.
		for ctxName, src := range flat.Contexts {
			switch s := src.(type) {
			case llbContext:
				if namedLLB[name] == nil {
					namedLLB[name] = map[string]llb.State{}
				}
				namedLLB[name][ctxName] = s.State
			case stageContext:
				if s.Stage != nil && c.StageResolver != nil {
					st, err := s.Stage.State(c)
					if err != nil {
						return nil, fmt.Errorf("target %q context %q: %w", name, ctxName, err)
					}
					if namedLLB[name] == nil {
						namedLLB[name] = map[string]llb.State{}
					}
					namedLLB[name][ctxName] = st
				}
			}
		}
	}

	return &ResolvedResult{
		Targets:        bakeTargets,
		Groups:         resolvedGroups,
		LLBStates:      llbStates,
		StageRefs:      stageRefs,
		SourceTargets:  neededTargets,
		NamedLLBInputs: namedLLB,
	}, nil
}

// ToBuildOpts converts resolved bake targets into buildx build.Options, wiring
// LLB states onto Inputs.ContextState and NamedContexts[name].State.
func (r *ResolvedResult) ToBuildOpts(inp *bake.Input) (map[string]build.Options, error) {
	for name := range r.LLBStates {
		t := r.Targets[name]
		if t == nil {
			continue
		}
		if t.DockerfileInline == nil || *t.DockerfileInline == "" {
			if t.Dockerfile == nil || *t.Dockerfile == "" || *t.Dockerfile == "Dockerfile" {
				inline := DefaultLLBDockerfile
				t.DockerfileInline = &inline
			}
		}
	}

	bo, err := bake.TargetsToBuildOpt(r.Targets, inp)
	if err != nil {
		return nil, err
	}

	for name, st := range r.LLBStates {
		opt, ok := bo[name]
		if !ok {
			continue
		}
		stCopy := st
		opt.Inputs.ContextState = &stCopy
		bo[name] = opt
	}

	for name, ctxMap := range r.NamedLLBInputs {
		opt, ok := bo[name]
		if !ok {
			continue
		}
		if opt.Inputs.NamedContexts == nil {
			opt.Inputs.NamedContexts = map[string]build.NamedContext{}
		}
		for ctxName, st := range ctxMap {
			stCopy := st
			opt.Inputs.NamedContexts[ctxName] = build.NamedContext{
				Path:  "llb://" + ctxName,
				State: &stCopy,
			}
		}
		bo[name] = opt
	}

	return bo, nil
}

// MarshalJSON renders the resolved programmable build graph as JSON.
func (r *ResolvedResult) MarshalJSON() ([]byte, error) {
	stageMap := map[string]string{}
	for name, ref := range r.StageRefs {
		stageMap[name] = ref.String()
	}
	var llbNames []string
	for name := range r.LLBStates {
		llbNames = append(llbNames, name)
	}
	sort.Strings(llbNames)

	def := struct {
		Group  map[string]*bake.Group  `json:"group,omitempty"`
		Target map[string]*bake.Target `json:"target"`
		LLB    []string                `json:"llb,omitempty"`
		Stages map[string]string       `json:"stages,omitempty"`
	}{
		Group:  r.Groups,
		Target: r.Targets,
		LLB:    llbNames,
		Stages: stageMap,
	}
	return json.MarshalIndent(def, "", "  ")
}

// flattenTarget merges pointer-based Inherits recursively (parent first, child wins).
func flattenTarget(t *Target) *Target {
	visited := map[*Target]bool{}
	var merge func(dst, src *Target)
	merge = func(dst, src *Target) {
		if src == nil || visited[src] {
			return
		}
		visited[src] = true
		for _, parent := range src.Inherits {
			merge(dst, parent)
		}
		if src.Description != "" {
			dst.Description = src.Description
		}
		if src.BaseStage != nil {
			dst.BaseStage = src.BaseStage
		}
		if src.Frontend != nil {
			dst.Frontend = src.Frontend
		}
		if src.Stage != "" {
			dst.Stage = src.Stage
		}
		if src.Context != nil {
			dst.Context = src.Context
		}
		if src.Dockerfile != "" {
			dst.Dockerfile = src.Dockerfile
		}
		if src.DockerfileInline != "" {
			dst.DockerfileInline = src.DockerfileInline
		}
		if src.NetworkMode != "" {
			dst.NetworkMode = src.NetworkMode
		}
		if src.ShmSize != "" {
			dst.ShmSize = src.ShmSize
		}
		if src.Call != "" {
			dst.Call = src.Call
		}
		if src.Pull != nil {
			v := *src.Pull
			dst.Pull = &v
		}
		if src.NoCache != nil {
			v := *src.NoCache
			dst.NoCache = &v
		}
		if src.State != nil {
			dst.State = src.State
		}
		if src.LLB != nil {
			dst.LLB = src.LLB
		}
		if src.Resources != nil {
			r := *src.Resources
			dst.Resources = &r
		}
		copyMap(&dst.Contexts, src.Contexts)
		copyMap(&dst.Args, src.Args)
		copyMap(&dst.Labels, src.Labels)
		copyMap(&dst.ExtraHosts, src.ExtraHosts)
		if src.Tags != nil {
			dst.Tags = slices.Clone(src.Tags)
		}
		if src.Platforms != nil {
			dst.Platforms = slices.Clone(src.Platforms)
		}
		if src.Outputs != nil {
			dst.Outputs = slices.Clone(src.Outputs)
		}
		if src.CacheTo != nil {
			dst.CacheTo = slices.Clone(src.CacheTo)
		}
		dst.CacheFrom = append(dst.CacheFrom, src.CacheFrom...)
		dst.Secrets = append(dst.Secrets, src.Secrets...)
		dst.SSH = append(dst.SSH, src.SSH...)
		dst.Attest = append(dst.Attest, src.Attest...)
		dst.Policy = append(dst.Policy, src.Policy...)
		dst.Annotations = append(dst.Annotations, src.Annotations...)
		dst.NoCacheFilter = append(dst.NoCacheFilter, src.NoCacheFilter...)
		dst.Ulimits = append(dst.Ulimits, src.Ulimits...)
		dst.Entitlements = append(dst.Entitlements, src.Entitlements...)
	}

	out := NewTarget(t.Name)
	merge(out, t)
	return out
}

func (t *Target) toBakeTarget() (*bake.Target, error) {
	bt := &bake.Target{
		Name:          t.Name,
		Description:   t.Description,
		Annotations:   slices.Clone(t.Annotations),
		Tags:          slices.Clone(t.Tags),
		Pull:          t.Pull,
		NoCache:       t.NoCache,
		NoCacheFilter: slices.Clone(t.NoCacheFilter),
		Ulimits:       slices.Clone(t.Ulimits),
		Entitlements:  slices.Clone(t.Entitlements),
	}

	if t.Context != nil {
		s := t.Context.String()
		bt.Context = &s
	} else if t.Frontend != nil && t.Frontend.Context != nil {
		s := t.Frontend.Context.String()
		bt.Context = &s
	}

	if t.Dockerfile != "" {
		s := t.Dockerfile
		bt.Dockerfile = &s
	} else if t.Frontend != nil && t.Frontend.Filename != "" {
		s := t.Frontend.Filename
		bt.Dockerfile = &s
	}

	setStrPtr(&bt.DockerfileInline, t.DockerfileInline)
	setStrPtr(&bt.Target, t.Stage)
	setStrPtr(&bt.NetworkMode, t.NetworkMode)
	setStrPtr(&bt.ShmSize, t.ShmSize)
	setStrPtr(&bt.Call, t.Call)

	if len(t.Contexts) > 0 {
		bt.Contexts = make(map[string]string, len(t.Contexts))
		for k, v := range t.Contexts {
			if v != nil {
				bt.Contexts[k] = v.String()
			}
		}
	}

	if len(t.Args) > 0 {
		bt.Args = strMapPtr(t.Args)
	}
	if len(t.Labels) > 0 {
		bt.Labels = strMapPtr(t.Labels)
	}
	if len(t.ExtraHosts) > 0 {
		bt.ExtraHosts = strMapPtr(t.ExtraHosts)
	}

	for _, p := range t.Platforms {
		bt.Platforms = append(bt.Platforms, platforms.Format(p))
	}

	if len(t.Outputs) > 0 {
		exports, err := parseTextSlice[buildflags.ExportEntry](stringSlice(t.Outputs))
		if err != nil {
			return nil, fmt.Errorf("invalid output: %w", err)
		}
		bt.Outputs = exports
	}
	if len(t.CacheFrom) > 0 {
		cf, err := buildflags.ParseCacheEntry(stringSlice(t.CacheFrom))
		if err != nil {
			return nil, fmt.Errorf("invalid cache-from: %w", err)
		}
		bt.CacheFrom = cf
	}
	if len(t.CacheTo) > 0 {
		ct, err := buildflags.ParseCacheEntry(stringSlice(t.CacheTo))
		if err != nil {
			return nil, fmt.Errorf("invalid cache-to: %w", err)
		}
		bt.CacheTo = ct
	}
	if len(t.Secrets) > 0 {
		secs, err := parseTextSlice[buildflags.Secret](stringSlice(t.Secrets))
		if err != nil {
			return nil, fmt.Errorf("invalid secret: %w", err)
		}
		bt.Secrets = secs
	}
	if len(t.SSH) > 0 {
		ssh, err := parseTextSlice[buildflags.SSH](stringSlice(t.SSH))
		if err != nil {
			return nil, fmt.Errorf("invalid ssh: %w", err)
		}
		bt.SSH = ssh
	}
	if len(t.Attest) > 0 {
		atts, err := parseTextSlice[buildflags.Attest](stringSlice(t.Attest))
		if err != nil {
			return nil, fmt.Errorf("invalid attest: %w", err)
		}
		bt.Attest = atts
	}
	if len(t.Policy) > 0 {
		for _, p := range t.Policy {
			cfg, err := buildflags.ParsePolicyConfig(p.String())
			if err != nil {
				return nil, fmt.Errorf("invalid policy: %w", err)
			}
			bt.Policy = append(bt.Policy, cfg)
		}
	}
	return bt, nil
}

func matchNames(groups map[string]*Group, targets map[string]*Target, pattern string) []string {
	var out []string
	for name := range groups {
		if ok, err := path.Match(pattern, name); ok && err == nil {
			out = append(out, name)
		}
	}
	for name := range targets {
		if ok, err := path.Match(pattern, name); ok && err == nil {
			out = append(out, name)
		}
	}
	if len(out) == 0 {
		return []string{pattern}
	}
	return out
}

func parseOverrides(bc *bake.Config, raw []string) (map[string]map[string]bake.Override, error) {
	if len(raw) == 0 {
		return map[string]map[string]bake.Override{}, nil
	}
	out := map[string]map[string]bake.Override{}
	for _, item := range raw {
		keyPart, val, hasEq := strings.Cut(item, "=")
		appendTo := false
		if strings.HasSuffix(keyPart, "+") {
			appendTo = true
			keyPart = strings.TrimSuffix(keyPart, "+")
		}
		pattern, field, hasDot := strings.Cut(keyPart, ".")
		if !hasDot || !hasEq {
			return nil, fmt.Errorf("invalid override %s, expected target.field=value", item)
		}

		matched := false
		for _, t := range bc.Targets {
			ok, err := path.Match(pattern, t.Name)
			if err != nil {
				return nil, fmt.Errorf("invalid override pattern %q: %w", pattern, err)
			}
			if !ok {
				continue
			}
			matched = true
			if out[t.Name] == nil {
				out[t.Name] = map[string]bake.Override{}
			}
			ov := out[t.Name][field]
			base, _, _ := strings.Cut(field, ".")
			switch base {
			case "output", "cache-to", "cache-from", "tags", "platform", "secrets", "ssh", "attest", "entitlements", "network", "annotations", "policy", "no-cache-filter", "ulimits":
				ov.Append = appendTo
				ov.ArrValue = append(ov.ArrValue, val)
			default:
				ov.Value = val
			}
			out[t.Name][field] = ov
		}
		if !matched {
			return nil, fmt.Errorf("could not find any target matching %q", pattern)
		}
	}
	return out, nil
}

func strMapPtr(in map[string]string) map[string]*string {
	out := make(map[string]*string, len(in))
	for k, v := range in {
		val := v
		out[k] = &val
	}
	return out
}

func copyMap[K comparable, V any](dst *map[K]V, src map[K]V) {
	if len(src) == 0 {
		return
	}
	if *dst == nil {
		*dst = make(map[K]V, len(src))
	}
	maps.Copy(*dst, src)
}

func setStrPtr(dst **string, v string) {
	if v == "" {
		return
	}
	s := v
	*dst = &s
}

func stringSlice[T fmt.Stringer](in []T) []string {
	out := make([]string, len(in))
	for i, item := range in {
		out[i] = item.String()
	}
	return out
}

func parseTextSlice[T any, PT interface {
	*T
	UnmarshalText([]byte) error
}](items []string) ([]*T, error) {
	out := make([]*T, 0, len(items))
	for _, item := range items {
		if item == "" {
			continue
		}
		v := new(T)
		if err := PT(v).UnmarshalText([]byte(item)); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

func dedupStrings(in []string) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, len(in))
	for _, s := range in {
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

// CLIOptions mirrors docker buildx bake flags for programmable Go bake programs.
type CLIOptions struct {
	Overrides    []string
	Vars         []string
	Policy       []string
	Allow        []string
	Builder      string
	Progress     string
	SBOM         string
	Provenance   string
	Call         string
	Check        bool
	Load         bool
	Push         bool
	NoCache      bool
	NoCacheSet   bool
	Pull         bool
	PullSet      bool
	Print        bool
	List         string
	MetadataFile string
}

// RunCLI executes a programmable Go bake configuration with the full
// docker buildx bake CLI flag surface, solving Dockerfiles and BuildKit LLB
// targets in parallel and writing multiple configured exports.
func RunCLI(configure func(*Context) error) error {
	var opts CLIOptions
	cmd := &cobra.Command{
		Use:   "bago [OPTIONS] [TARGET...]",
		Short: "Programmable docker buildx bake in Go using BuildKit LLB",
		RunE: func(cmd *cobra.Command, args []string) error {
			opts.NoCacheSet = cmd.Flags().Lookup("no-cache").Changed
			opts.PullSet = cmd.Flags().Lookup("pull").Changed
			if opts.Check && opts.Call == "" {
				opts.Call = "check"
			}
			return executeCLI(cmd.Context(), args, opts, configure)
		},
		SilenceUsage:  true,
		SilenceErrors: true,
	}

	f := cmd.Flags()
	f.StringArrayVar(&opts.Overrides, "set", nil, `Override target value (e.g., "targetpattern.key=value")`)
	f.StringArrayVar(&opts.Vars, "var", nil, `Set a variable value (e.g., "name=value")`)
	f.StringArrayVar(&opts.Policy, "policy", nil, `Global policy evaluation options`)
	f.StringArrayVar(&opts.Allow, "allow", nil, "Allow build to access specified resources")
	f.StringVar(&opts.Builder, "builder", "", "Override the configured builder instance")
	f.StringVar(&opts.Progress, "progress", "auto", `Set type of progress output ("auto", "plain", "tty", "rawjson")`)
	f.StringVar(&opts.SBOM, "sbom", "", `Shorthand for "--set=*.attest=type=sbom"`)
	f.StringVar(&opts.Provenance, "provenance", "", `Shorthand for "--set=*.attest=type=provenance"`)
	f.StringVar(&opts.Call, "call", "", `Set method for evaluating build ("check", "outline", "targets")`)
	f.BoolVar(&opts.Check, "check", false, `Shorthand for "--call=check"`)
	f.BoolVar(&opts.Load, "load", false, `Shorthand for "--set=*.output=type=docker"`)
	f.BoolVar(&opts.Push, "push", false, `Shorthand for "--set=*.output=type=registry"`)
	f.BoolVar(&opts.NoCache, "no-cache", false, "Do not use cache when building the image")
	f.BoolVar(&opts.Pull, "pull", false, "Always attempt to pull all referenced images")
	f.BoolVar(&opts.Print, "print", false, "Print the resolved bake graph as JSON without building")
	f.StringVar(&opts.List, "list", "", `List targets or variables ("targets", "variables", or "type=targets,format=json")`)
	f.StringVar(&opts.MetadataFile, "metadata-file", "", "Write build result metadata to the file")

	return cmd.Execute()
}

func executeCLI(ctx context.Context, targets []string, opts CLIOptions, configure func(*Context) error) error {
	if opts.Print && opts.List != "" {
		return fmt.Errorf("--print and --list are mutually exclusive")
	}
	if configure == nil {
		return fmt.Errorf("nil configure callback")
	}

	bctx := NewContext(ctx)
	bctx.Builder = opts.Builder
	bctx.Defaults["BAKE_CMD_CONTEXT"] = "cwd://"
	bctx.Defaults["BAKE_LOCAL_PLATFORM"] = platforms.Format(platforms.DefaultSpec())

	for _, entry := range opts.Vars {
		k, v, ok := strings.Cut(entry, "=")
		if !ok || k == "" {
			return fmt.Errorf("invalid variable %q, expected key=value", entry)
		}
		bctx.Vars[k] = v
	}

	if err := configure(bctx); err != nil {
		return err
	}

	if opts.List != "" {
		return printCLIList(os.Stdout, opts.List, bctx)
	}

	overrides := append([]string{}, opts.Overrides...)
	if opts.Push {
		overrides = append(overrides, "*.push=true")
	}
	if opts.Load {
		overrides = append(overrides, "*.load=true")
	}
	if opts.Call != "" {
		overrides = append(overrides, "*.call="+opts.Call)
	}
	if opts.NoCacheSet {
		overrides = append(overrides, fmt.Sprintf("*.no-cache=%t", opts.NoCache))
	}
	if opts.PullSet {
		overrides = append(overrides, fmt.Sprintf("*.pull=%t", opts.Pull))
	}
	if opts.SBOM != "" {
		overrides = append(overrides, "*.attest="+buildflags.CanonicalizeAttest("sbom", opts.SBOM))
	}
	if opts.Provenance != "" {
		overrides = append(overrides, "*.attest="+buildflags.CanonicalizeAttest("provenance", opts.Provenance))
	}
	for _, p := range opts.Policy {
		overrides = append(overrides, "*.policy+="+p)
	}

	ent, err := bake.ParseEntitlements(opts.Allow)
	if err != nil {
		return err
	}
	wd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("failed to get working directory: %w", err)
	}
	ent.FSRead = append(ent.FSRead, wd)
	ent.FSWrite = append(ent.FSWrite, wd)

	resolved, err := bctx.Resolve(targets, overrides, &ent)
	if err != nil {
		return err
	}

	if opts.Print {
		dt, err := resolved.MarshalJSON()
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(os.Stdout, string(dt))
		return err
	}

	bo, err := resolved.ToBuildOpts(nil)
	if err != nil {
		return err
	}

	dockerCli, err := command.NewDockerCli()
	if err != nil {
		return err
	}
	if err := dockerCli.Initialize(flags.NewClientOptions()); err != nil {
		return err
	}

	authProvider := authprovider.NewDockerAuthProvider(authprovider.DockerAuthProviderConfig{
		AuthConfigProvider: dockerconfig.LoadAuthConfig(dockerCli),
	})
	for k, opt := range bo {
		opt.Session = append(opt.Session, authProvider)
		bo[k] = opt
	}

	b, err := builder.New(dockerCli,
		builder.WithName(opts.Builder),
		builder.WithContextPathHash(wd),
	)
	if err != nil {
		return err
	}
	nodes, err := b.LoadNodes(ctx)
	if err != nil {
		return err
	}

	progressMode := progressui.DisplayMode(opts.Progress)
	printer, err := progress.NewPrinter(ctx, os.Stderr, progressMode,
		progress.WithDesc(
			fmt.Sprintf("building with %q instance using %s driver", b.Name, b.Driver),
			fmt.Sprintf("%s:%s", b.Driver, b.Name),
		),
	)
	if err != nil {
		return err
	}

	resp, buildErr := build.Build(ctx, nodes, bo, dockerutil.NewClient(dockerCli), confutil.NewConfig(dockerCli), printer)
	if waitErr := printer.Wait(); buildErr == nil {
		buildErr = waitErr
	}
	if buildErr != nil {
		return buildErr
	}

	if opts.MetadataFile != "" {
		dt := make(map[string]any, len(resp))
		for name, r := range resp {
			dt[name] = r.ExporterResponse
		}
		raw, err := json.MarshalIndent(dt, "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(opts.MetadataFile, raw, 0o644); err != nil {
			return err
		}
	}
	return nil
}

func printCLIList(w io.Writer, spec string, bctx *Context) error {
	listType, format := "", "table"
	if !strings.Contains(spec, "=") {
		listType = spec
	} else {
		for _, part := range strings.Split(spec, ",") {
			k, v, ok := strings.Cut(part, "=")
			if !ok {
				return fmt.Errorf("invalid list option %q", part)
			}
			switch strings.TrimSpace(k) {
			case "type":
				listType = strings.TrimSpace(v)
			case "format":
				format = strings.TrimSpace(v)
			default:
				return fmt.Errorf("unknown list key %q", k)
			}
		}
	}
	if listType != "targets" && listType != "variables" {
		return fmt.Errorf("invalid list type %q (expected targets or variables)", listType)
	}
	if format != "table" && format != "json" {
		return fmt.Errorf("invalid list format %q (expected table or json)", format)
	}

	if listType == "variables" {
		type varItem struct {
			Name  string `json:"name"`
			Value string `json:"value"`
		}
		seen := map[string]bool{}
		var keys []string
		for k := range bctx.Defaults {
			seen[k] = true
			keys = append(keys, k)
		}
		for k := range bctx.Vars {
			if !seen[k] {
				keys = append(keys, k)
			}
		}
		slices.Sort(keys)
		items := make([]varItem, 0, len(keys))
		for _, k := range keys {
			items = append(items, varItem{Name: k, Value: bctx.Var(k, "")})
		}
		if format == "json" {
			enc := json.NewEncoder(w)
			enc.SetIndent("", "  ")
			return enc.Encode(items)
		}
		tw := tabwriter.NewWriter(w, 1, 8, 1, '\t', 0)
		defer tw.Flush()
		fmt.Fprintln(tw, "VARIABLE\tVALUE")
		for _, it := range items {
			fmt.Fprintf(tw, "%s\t%s\n", it.Name, it.Value)
		}
		return nil
	}

	type targetItem struct {
		Name        string `json:"name"`
		Kind        string `json:"kind"`
		Source      string `json:"source,omitempty"`
		Description string `json:"description,omitempty"`
	}
	var items []targetItem
	for _, g := range bctx.Groups {
		var members []string
		for _, t := range g.Targets {
			if t != nil {
				members = append(members, t.Name)
			}
		}
		for _, sub := range g.Groups {
			if sub != nil {
				members = append(members, sub.Name)
			}
		}
		slices.Sort(members)
		desc := g.Description
		if len(members) > 0 {
			if desc != "" {
				desc += " (" + strings.Join(members, ", ") + ")"
			} else {
				desc = strings.Join(members, ", ")
			}
		}
		items = append(items, targetItem{Name: g.Name, Kind: "group", Description: desc})
	}
	for _, t := range bctx.Targets {
		if strings.HasPrefix(t.Name, "_") {
			continue
		}
		kind, src := "dockerfile", t.Dockerfile
		switch {
		case t.LLB != nil || t.State != nil:
			kind, src = "llb", "llb"
		case t.BaseStage != nil:
			kind, src = "stage", t.BaseStage.String()
		case t.Frontend != nil:
			kind, src = t.Frontend.Kind, t.Frontend.Filename
		}
		items = append(items, targetItem{Name: t.Name, Kind: kind, Source: src, Description: t.Description})
	}
	slices.SortFunc(items, func(a, b targetItem) int { return cmp.Compare(a.Name, b.Name) })
	if format == "json" {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(items)
	}
	tw := tabwriter.NewWriter(w, 1, 8, 1, '\t', 0)
	defer tw.Flush()
	fmt.Fprintln(tw, "TARGET\tKIND\tSOURCE\tDESCRIPTION")
	for _, it := range items {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", it.Name, it.Kind, it.Source, it.Description)
	}
	return nil
}
