package bakego

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"sort"

	"github.com/docker/buildx/bake"
	"github.com/moby/buildkit/client/llb"
)

// ListItem describes a single target or group returned by --list targets.
type ListItem struct {
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	Source      string `json:"source,omitempty"`
	Description string `json:"description,omitempty"`
}

// VarItem describes a single variable returned by --list variables.
type VarItem struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// WirePayload is the JSON envelope exchanged between the compiled Go bake
// program (executed via `go run`) and the bago CLI process.
type WirePayload struct {
	Targets      map[string]*bake.Target      `json:"targets,omitempty"`
	Groups       map[string]*bake.Group       `json:"groups,omitempty"`
	Stages       map[string]string            `json:"stages,omitempty"`
	LLBDefs      map[string][]byte            `json:"llb_defs,omitempty"`
	NamedLLBDefs map[string]map[string][]byte `json:"named_llb_defs,omitempty"`
	ListItems    []ListItem                   `json:"list_items,omitempty"`
	VarItems     []VarItem                    `json:"var_items,omitempty"`
	PrintJSON    []byte                       `json:"print_json,omitempty"`
}

// MarshalLLBState serializes any BuildKit llb.State (including graphs built
// with llbbuild, imagemetaresolver, sourceresolver, or Lumet instructions)
// into a lossless binary LLB definition.
func MarshalLLBState(ctx context.Context, st llb.State) ([]byte, error) {
	def, err := st.Marshal(ctx)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := llb.WriteTo(def, &buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// UnmarshalLLBState reconstructs an llb.State from bytes produced by
// MarshalLLBState.
func UnmarshalLLBState(raw []byte) (llb.State, error) {
	if len(raw) == 0 {
		return llb.Scratch(), fmt.Errorf("empty LLB definition")
	}
	def, err := llb.ReadFrom(bytes.NewReader(raw))
	if err != nil {
		return llb.Scratch(), err
	}
	op, err := llb.NewDefinitionOp(def.ToPB())
	if err != nil {
		return llb.Scratch(), err
	}
	return llb.NewState(op), nil
}

// ToWire serializes a ResolvedResult (including all evaluated LLB states and
// named LLB contexts) into a WirePayload.
func (r *ResolvedResult) ToWire(ctx context.Context) (*WirePayload, error) {
	out := &WirePayload{
		Targets: maps.Clone(r.Targets),
		Groups:  maps.Clone(r.Groups),
		Stages:  make(map[string]string, len(r.StageRefs)),
	}
	for name, ref := range r.StageRefs {
		out.Stages[name] = ref.String()
	}
	if len(r.LLBStates) > 0 {
		out.LLBDefs = make(map[string][]byte, len(r.LLBStates))
		for name, st := range r.LLBStates {
			raw, err := MarshalLLBState(ctx, st)
			if err != nil {
				return nil, fmt.Errorf("marshaling LLB state for target %q: %w", name, err)
			}
			out.LLBDefs[name] = raw
		}
	}
	if len(r.NamedLLBInputs) > 0 {
		out.NamedLLBDefs = make(map[string]map[string][]byte, len(r.NamedLLBInputs))
		for tName, ctxMap := range r.NamedLLBInputs {
			m := make(map[string][]byte, len(ctxMap))
			for ctxName, st := range ctxMap {
				raw, err := MarshalLLBState(ctx, st)
				if err != nil {
					return nil, fmt.Errorf("marshaling named LLB context %q for target %q: %w", ctxName, tName, err)
				}
				m[ctxName] = raw
			}
			out.NamedLLBDefs[tName] = m
		}
	}
	return out, nil
}

// ToResolvedResult reconstructs a ResolvedResult from a WirePayload.
func (w *WirePayload) ToResolvedResult() (*ResolvedResult, error) {
	res := &ResolvedResult{
		Targets:        maps.Clone(w.Targets),
		Groups:         maps.Clone(w.Groups),
		LLBStates:      make(map[string]llb.State, len(w.LLBDefs)),
		StageRefs:      make(map[string]*StageRef, len(w.Stages)),
		NamedLLBInputs: make(map[string]map[string]llb.State, len(w.NamedLLBDefs)),
	}
	for name, raw := range w.LLBDefs {
		st, err := UnmarshalLLBState(raw)
		if err != nil {
			return nil, fmt.Errorf("unmarshaling LLB state for target %q: %w", name, err)
		}
		res.LLBStates[name] = st
	}
	for tName, ctxMap := range w.NamedLLBDefs {
		m := make(map[string]llb.State, len(ctxMap))
		for ctxName, raw := range ctxMap {
			st, err := UnmarshalLLBState(raw)
			if err != nil {
				return nil, fmt.Errorf("unmarshaling named LLB context %q for target %q: %w", ctxName, tName, err)
			}
			m[ctxName] = st
		}
		res.NamedLLBInputs[tName] = m
	}
	return res, nil
}

// CollectListItems extracts sorted target and group metadata for --list targets.
func (c *Context) CollectListItems() []ListItem {
	var items []ListItem
	for _, g := range c.Groups {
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
		sort.Strings(members)
		desc := g.Description
		if len(members) > 0 {
			if desc != "" {
				desc += " (" + joinComma(members) + ")"
			} else {
				desc = joinComma(members)
			}
		}
		items = append(items, ListItem{Name: g.Name, Kind: "group", Description: desc})
	}
	for _, t := range c.Targets {
		if len(t.Name) > 0 && t.Name[0] == '_' {
			continue
		}
		kind := "dockerfile"
		src := t.Dockerfile
		switch {
		case t.LLB != nil || t.State != nil:
			kind = "llb"
			src = "llb"
		case t.BaseStage != nil:
			kind = "stage"
			src = t.BaseStage.String()
		case t.Frontend != nil:
			kind = t.Frontend.Kind
			src = t.Frontend.Filename
		}
		items = append(items, ListItem{
			Name:        t.Name,
			Kind:        kind,
			Source:      src,
			Description: t.Description,
		})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	return items
}

// CollectVarItems extracts sorted variable definitions for --list variables.
func (c *Context) CollectVarItems() []VarItem {
	seen := map[string]bool{}
	var keys []string
	for k := range c.Defaults {
		seen[k] = true
		keys = append(keys, k)
	}
	for k := range c.Vars {
		if !seen[k] {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	items := make([]VarItem, 0, len(keys))
	for _, k := range keys {
		items = append(items, VarItem{Name: k, Value: c.Var(k, "")})
	}
	return items
}

func joinComma(parts []string) string {
	out := ""
	for i, p := range parts {
		if i > 0 {
			out += ", "
		}
		out += p
	}
	return out
}
