package interp

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/dexnore/bago/pkg/bakego"

	"github.com/traefik/yaegi/interp"
	"github.com/traefik/yaegi/stdlib"
)

type Options struct {
	GoPath        string
	Vars          map[string]string
	Defaults      map[string]string
	Builder       string
	StageResolver bakego.StageResolver
	ExtraSymbols  []interp.Exports
}

type Evaluator struct {
	opts Options
}

func New(opts Options) *Evaluator {
	return &Evaluator{opts: opts}
}

func (e *Evaluator) EvalFiles(ctx context.Context, paths []string) (*bakego.Context, error) {
	if len(paths) == 0 {
		return nil, fmt.Errorf("no Go bake files provided")
	}

	merged := bakego.NewContext(ctx)
	merged.Builder = e.opts.Builder
	merged.StageResolver = e.opts.StageResolver
	for k, v := range e.opts.Defaults {
		merged.Defaults[k] = v
	}
	for k, v := range e.opts.Vars {
		merged.Vars[k] = v
	}

	for _, p := range paths {
		bctx, err := e.evalSingleFile(ctx, p, merged.Vars, merged.Defaults)
		if err != nil {
			return nil, fmt.Errorf("evaluating %s: %w", p, err)
		}
		merged.Merge(bctx)
	}
	return merged, nil
}

func (e *Evaluator) EvalSource(ctx context.Context, src string) (*bakego.Context, error) {
	bctx := bakego.NewContext(ctx)
	bctx.Builder = e.opts.Builder
	bctx.StageResolver = e.opts.StageResolver
	for k, v := range e.opts.Defaults {
		bctx.Defaults[k] = v
	}
	for k, v := range e.opts.Vars {
		bctx.Vars[k] = v
	}

	i, err := e.newVM()
	if err != nil {
		return nil, err
	}
	if _, err := i.Eval(src); err != nil {
		return nil, err
	}
	if err := invokeEntrypoint(i, bctx); err != nil {
		return nil, err
	}
	return bctx, nil
}

func (e *Evaluator) evalSingleFile(ctx context.Context, path string, vars, defaults map[string]string) (*bakego.Context, error) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		absPath = path
	}

	bctx := bakego.NewContext(ctx)
	bctx.Builder = e.opts.Builder
	bctx.StageResolver = e.opts.StageResolver
	for k, v := range defaults {
		bctx.Defaults[k] = v
	}
	for k, v := range vars {
		bctx.Vars[k] = v
	}

	i, err := e.newVM()
	if err != nil {
		return nil, err
	}
	if _, err := i.EvalPathWithContext(ctx, absPath); err != nil {
		return nil, fmt.Errorf("%s: %w", absPath, err)
	}
	if err := invokeEntrypoint(i, bctx); err != nil {
		return nil, fmt.Errorf("%s: %w", absPath, err)
	}
	return bctx, nil
}

func (e *Evaluator) newVM() (*interp.Interpreter, error) {
	i := interp.New(interp.Options{GoPath: e.opts.GoPath})
	if err := i.Use(stdlib.Symbols); err != nil {
		return nil, fmt.Errorf("loading stdlib symbols: %w", err)
	}
	if err := i.Use(Symbols()); err != nil {
		return nil, fmt.Errorf("loading bago/lumet/llb symbols: %w", err)
	}
	for _, extra := range e.opts.ExtraSymbols {
		if err := i.Use(extra); err != nil {
			return nil, fmt.Errorf("loading extra symbols: %w", err)
		}
	}
	return i, nil
}

func invokeEntrypoint(i *interp.Interpreter, bctx *bakego.Context) error {
	for _, name := range []string{"Configure", "Bake"} {
		v, err := i.Eval(name)
		if err != nil {
			continue
		}
		if fn, ok := v.Interface().(func(*bakego.Context) error); ok {
			return fn(bctx)
		}
		if fn, ok := v.Interface().(func(*bakego.Context)); ok {
			fn(bctx)
			return nil
		}
		return fmt.Errorf("entrypoint %s has unsupported signature %T", name, v.Interface())
	}

	if v, err := i.Eval("Main"); err == nil {
		if fn, ok := v.Interface().(func() *bakego.Context); ok {
			if out := fn(); out != nil {
				bctx.Merge(out)
			}
			return nil
		}
		return fmt.Errorf("entrypoint Main has unsupported signature %T", v.Interface())
	}

	return fmt.Errorf("no supported entrypoint found (define Configure, Bake, or Main)")
}
