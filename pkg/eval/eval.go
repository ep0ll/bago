// Package eval interprets Go-based docker buildx bake definitions using Yaegi.
//
// Interpreted files may define either:
//   - func Configure(c *bakego.Context) error (preferred; receives the context directly)
//   - func Configure(c *bakego.Context)
//   - func main() using bakego.Active()
//
// When a file declares both Configure and main, Configure is invoked directly so
// errors are returned cleanly instead of terminating the host process via os.Exit.
package eval

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/dexnore/bago/pkg/bakego"
	"github.com/traefik/yaegi/interp"
	"github.com/traefik/yaegi/stdlib"
	"github.com/traefik/yaegi/stdlib/unrestricted"
)

type Options struct {
	Stdin        io.Reader
	Stdout       io.Writer
	Stderr       io.Writer
	Args         []string
	Env          []string
	GoPath       string
	BuildTags    []string
	SourceFS     fs.FS
	Unrestricted bool
	ExtraSymbols interp.Exports
}

type Evaluator struct {
	opts Options
}

func New(opts Options) *Evaluator {
	return &Evaluator{opts: opts}
}

func EvalFiles(bctx *bakego.Context, files []string, opts Options) error {
	return New(opts).EvalFiles(bctx, files)
}

func (e *Evaluator) EvalFiles(bctx *bakego.Context, files []string) error {
	if bctx == nil {
		return errors.New("eval: nil bakego.Context")
	}
	if len(files) == 0 {
		return errors.New("eval: no bake files provided")
	}
	for _, f := range files {
		if err := e.EvalFile(bctx, f); err != nil {
			return err
		}
	}
	return nil
}

func (e *Evaluator) EvalFile(bctx *bakego.Context, path string) error {
	if bctx == nil {
		return errors.New("eval: nil bakego.Context")
	}
	if path == "" {
		return errors.New("eval: empty file path")
	}

	if path == "-" {
		in := e.opts.Stdin
		if in == nil {
			in = os.Stdin
		}
		return e.EvalReader(bctx, "stdin.go", in)
	}

	var (
		data []byte
		err  error
	)
	if e.opts.SourceFS != nil {
		data, err = fs.ReadFile(e.opts.SourceFS, filepath.ToSlash(path))
	} else {
		data, err = os.ReadFile(path)
	}
	if err != nil {
		return fmt.Errorf("reading bake file %q: %w", path, err)
	}

	return e.EvalSource(bctx, path, string(data))
}

func (e *Evaluator) EvalReader(bctx *bakego.Context, name string, r io.Reader) error {
	if r == nil {
		return errors.New("eval: nil reader")
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return fmt.Errorf("reading bake source %q: %w", name, err)
	}
	return e.EvalSource(bctx, name, string(data))
}

func (e *Evaluator) EvalSource(bctx *bakego.Context, name, src string) error {
	if bctx == nil {
		return errors.New("eval: nil bakego.Context")
	}
	if name == "" {
		name = "docker-bake.go"
	}

	ctx := bctx.Context
	if ctx == nil {
		ctx = context.Background()
	}

	i, err := e.newInterpreter()
	if err != nil {
		return err
	}

	fileAST, err := parser.ParseFile(i.FileSet(), name, src, parser.ParseComments)
	if err != nil {
		return fmt.Errorf("parsing %s: %w", name, err)
	}

	pkgName := fileAST.Name.Name
	hasConfigure := hasTopLevelFunc(fileAST, "Configure")
	hasMain := pkgName == "main" && hasTopLevelFunc(fileAST, "main")

	if hasConfigure && hasMain {
		fileAST.Decls = slices.DeleteFunc(fileAST.Decls, func(d ast.Decl) bool {
			fn, ok := d.(*ast.FuncDecl)
			return ok && fn.Recv == nil && fn.Name.Name == "main"
		})
	}

	prog, err := i.CompileAST(fileAST)
	if err != nil {
		return fmt.Errorf("compiling %s: %w", name, err)
	}

	restore := bakego.SetActiveContext(bctx)
	defer restore()

	if _, err := i.ExecuteWithContext(ctx, prog); err != nil {
		return formatEvalError(name, err)
	}

	if !hasConfigure {
		return nil
	}

	cfgRef := "Configure"
	if pkgName != "main" {
		cfgRef = pkgName + ".Configure"
	}
	v, err := i.Eval(cfgRef)
	if err != nil {
		return fmt.Errorf("looking up %s in %s: %w", cfgRef, name, err)
	}
	if !v.IsValid() || !v.CanInterface() {
		return fmt.Errorf("%s in %s is not callable", cfgRef, name)
	}

	switch fn := v.Interface().(type) {
	case func(*bakego.Context) error:
		if err := callWithContext(ctx, func() error { return fn(bctx) }); err != nil {
			return formatEvalError(name, err)
		}
	case func(*bakego.Context):
		if err := callWithContext(ctx, func() error { fn(bctx); return nil }); err != nil {
			return formatEvalError(name, err)
		}
	default:
		return fmt.Errorf("%s in %s has unsupported signature %T (expected func(*bakego.Context) error)", cfgRef, name, v.Interface())
	}

	return nil
}

func (e *Evaluator) newInterpreter() (*interp.Interpreter, error) {
	i := interp.New(interp.Options{
		GoPath:               e.opts.GoPath,
		BuildTags:            e.opts.BuildTags,
		Stdin:                e.opts.Stdin,
		Stdout:               e.opts.Stdout,
		Stderr:               e.opts.Stderr,
		Args:                 e.opts.Args,
		Env:                  e.opts.Env,
		SourcecodeFilesystem: e.opts.SourceFS,
		Unrestricted:         e.opts.Unrestricted,
	})

	if err := i.Use(stdlib.Symbols); err != nil {
		return nil, fmt.Errorf("loading stdlib symbols: %w", err)
	}
	if e.opts.Unrestricted {
		if err := i.Use(unrestricted.Symbols); err != nil {
			return nil, fmt.Errorf("loading unrestricted symbols: %w", err)
		}
	}
	if err := i.Use(Symbols()); err != nil {
		return nil, fmt.Errorf("loading bago symbols: %w", err)
	}
	if len(e.opts.ExtraSymbols) > 0 {
		if err := i.Use(e.opts.ExtraSymbols); err != nil {
			return nil, fmt.Errorf("loading extra symbols: %w", err)
		}
	}
	return i, nil
}

func hasTopLevelFunc(f *ast.File, name string) bool {
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if ok && fn.Recv == nil && fn.Name.Name == name {
			return true
		}
	}
	return false
}

func callWithContext(ctx context.Context, fn func() error) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	return fn()
}

func formatEvalError(name string, err error) error {
	var p interp.Panic
	if errors.As(err, &p) {
		return fmt.Errorf("executing %s: panic: %v\n%s", name, p.Value, string(p.Stack))
	}
	return fmt.Errorf("executing %s: %w", name, err)
}
