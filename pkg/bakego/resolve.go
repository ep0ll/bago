package bakego

import (
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"slices"
	"sort"
	"strings"

	"github.com/containerd/platforms"
	"github.com/docker/buildx/bake"
	"github.com/docker/buildx/build"
	"github.com/docker/buildx/util/buildflags"
	"github.com/moby/buildkit/client/llb"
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
		if len(src.Contexts) > 0 {
			if dst.Contexts == nil {
				dst.Contexts = map[string]ContextSource{}
			}
			maps.Copy(dst.Contexts, src.Contexts)
		}
		if len(src.Args) > 0 {
			if dst.Args == nil {
				dst.Args = map[string]string{}
			}
			maps.Copy(dst.Args, src.Args)
		}
		if len(src.Labels) > 0 {
			if dst.Labels == nil {
				dst.Labels = map[string]string{}
			}
			maps.Copy(dst.Labels, src.Labels)
		}
		if len(src.ExtraHosts) > 0 {
			if dst.ExtraHosts == nil {
				dst.ExtraHosts = map[string]string{}
			}
			maps.Copy(dst.ExtraHosts, src.ExtraHosts)
		}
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

	if t.DockerfileInline != "" {
		s := t.DockerfileInline
		bt.DockerfileInline = &s
	}
	if t.Stage != "" {
		s := t.Stage
		bt.Target = &s
	}
	if t.NetworkMode != "" {
		s := t.NetworkMode
		bt.NetworkMode = &s
	}
	if t.ShmSize != "" {
		s := t.ShmSize
		bt.ShmSize = &s
	}
	if t.Call != "" {
		s := t.Call
		bt.Call = &s
	}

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
		strs := make([]string, len(t.Outputs))
		for i, o := range t.Outputs {
			strs[i] = o.String()
		}
		exports, err := parseTextSlice[buildflags.ExportEntry](strs)
		if err != nil {
			return nil, fmt.Errorf("invalid output: %w", err)
		}
		bt.Outputs = exports
	}
	if len(t.CacheFrom) > 0 {
		strs := make([]string, len(t.CacheFrom))
		for i, c := range t.CacheFrom {
			strs[i] = c.String()
		}
		cf, err := buildflags.ParseCacheEntry(strs)
		if err != nil {
			return nil, fmt.Errorf("invalid cache-from: %w", err)
		}
		bt.CacheFrom = cf
	}
	if len(t.CacheTo) > 0 {
		strs := make([]string, len(t.CacheTo))
		for i, c := range t.CacheTo {
			strs[i] = c.String()
		}
		ct, err := buildflags.ParseCacheEntry(strs)
		if err != nil {
			return nil, fmt.Errorf("invalid cache-to: %w", err)
		}
		bt.CacheTo = ct
	}
	if len(t.Secrets) > 0 {
		strs := make([]string, len(t.Secrets))
		for i, s := range t.Secrets {
			strs[i] = s.String()
		}
		secs, err := parseTextSlice[buildflags.Secret](strs)
		if err != nil {
			return nil, fmt.Errorf("invalid secret: %w", err)
		}
		bt.Secrets = secs
	}
	if len(t.SSH) > 0 {
		strs := make([]string, len(t.SSH))
		for i, s := range t.SSH {
			strs[i] = s.String()
		}
		ssh, err := parseTextSlice[buildflags.SSH](strs)
		if err != nil {
			return nil, fmt.Errorf("invalid ssh: %w", err)
		}
		bt.SSH = ssh
	}
	if len(t.Attest) > 0 {
		strs := make([]string, len(t.Attest))
		for i, a := range t.Attest {
			strs[i] = a.String()
		}
		atts, err := parseTextSlice[buildflags.Attest](strs)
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
